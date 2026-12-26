package log

import (
	"errors"
	"io"
	"reflect"
	"syscall"
	"testing"
)

// Let a reader look after the whole line has been written, before it is
// known whether the disk will keep it.
type observingDisk struct {
	file
	observe func()
}

func (d observingDisk) Sync() error {
	d.observe()
	return syscall.ENOSPC
}

func TestReadersDuringFailedSync(t *testing.T) {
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
	}}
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
