package log

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Let a reader look after the whole line has been written, before it is
// known whether the disk will keep it.
type observingDisk struct {
	file
	observe func()
	err     error
}

func (d observingDisk) Sync() error {
	d.observe()
	return d.err
}

// lockless is a file on a system that knows no locks of this kind.
type lockless struct{ file }

func (lockless) Fd() uintptr { return ^uintptr(0) }

// marks are the ways in which a write is marked, or isn't.
var marks = map[string]func(*testing.T, *Log){
	"marked":             func(*testing.T, *Log) {},
	"a suspended reader": suspendReader,
	"no locks":           func(_ *testing.T, l *Log) { l.f = lockless{l.f} },
}

func TestReadersDuringFailedSync(t *testing.T) {
	for name, prepare := range marks {
		t.Run(name, func(t *testing.T) { readDuringFailedSync(t, prepare) })
	}
}

// suspendReader leaves a reader in the moment in which it has the lock.
func suspendReader(t *testing.T, l *Log) {
	t.Helper()
	f, err := os.Open(filepath.Join(l.Dir(), fileName))
	if err != nil {
		t.Fatal(err)
	}
	if err := lockRange(f, setLock, &unix.Flock_t{Type: unix.F_RDLCK}); err != nil {
		t.Fatal(err)
	}
	stuck := time.AfterFunc(10*time.Second, func() {
		t.Error("a write waits for the reader")
		unlock(f)
	})
	t.Cleanup(func() {
		stuck.Stop()
		_ = f.Close() // it was only read
	})
}

func readDuringFailedSync(t *testing.T, prepare func(*testing.T, *Log)) {
	t.Helper()
	l, first, err := Create(t.TempDir(), Session{})
	if err != nil {
		t.Fatal(err)
	}
	defer closeLog(t, l)
	dir := l.Dir()
	turn := appendTo(t, l, Turn{Turn: 1})
	reader, err := NewReader(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close() //nolint:errcheck // it was only read

	// A buffered reader may read ahead while asking for an older line.
	// Neither the snapshot nor its read-ahead may include the pending line.
	prepare(t, l)
	disk := l.f
	l.f = observingDisk{disk, func() {
		snapshot, records := open(t, dir)
		if snapshot.ReadOnly() != nil || !reflect.DeepEqual(records, []Record{first, turn}) {
			t.Errorf("the snapshot has %d records and error %v", len(records), snapshot.ReadOnly())
		}
		if info, ok := ReadInfo(dir); !ok || info.Title != "" {
			t.Errorf("the pending input gave the chat title %q", info.Title)
		}
		for _, want := range []Record{first, turn} {
			if got, err := reader.Next(); err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("got %+v and %v, want %+v", got, err, want)
			}
		}
	}, syscall.ENOSPC}
	if _, err := l.Append(Input{Text: "Never committed"}); !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("the disk returned %v", err)
	}
	l.f = disk
	end := appendTo(t, l, End{Turn: 1, How: EndFailed})
	if got, err := reader.Next(); err != nil || !reflect.DeepEqual(got, end) {
		t.Errorf("the reader got %+v and %v, want %+v", got, err, end)
	}
	if _, err := reader.Next(); !errors.Is(err, io.EOF) {
		t.Errorf("after the end, got %v, want EOF", err)
	}
}

func TestReadingWithoutLocks(t *testing.T) {
	dir, _ := newChat(t, t.TempDir())
	f, err := os.Open(filepath.Join(dir, fileName))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close() //nolint:errcheck // it was only read
	prefix, err := snapshot(lockless{f}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(prefix); err != nil || !bytes.Equal(got, readFile(t, dir)) {
		t.Errorf("got %q, %v", got, err)
	}
}

// Who has seen the file in the middle of a write finds another size after it, or
// has the record.
func TestSizeDuringAWrite(t *testing.T) {
	for name, prepare := range marks {
		t.Run(name, func(t *testing.T) {
			dir, records := newChat(t, t.TempDir())
			l, _ := open(t, dir)
			prepare(t, l)
			disk := l.f
			missed := map[int64]bool{}
			l.f = observingDisk{disk, func() {
				if seen, got := open(t, dir); len(got) == len(records) {
					missed[seen.Seen()] = true
				}
			}, nil}
			appendTo(t, l, Input{Text: "Water the thyme"})
			l.f = disk
			if size := int64(len(readFile(t, dir))); len(missed) == 0 || missed[size] {
				t.Errorf("the size is %d now and was one of %v", size, missed)
			}
		})
	}
}
