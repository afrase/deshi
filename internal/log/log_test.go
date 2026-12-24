package log

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

// newChat writes a small chat and gives its folder and records.
func newChat(t *testing.T, root string) (string, []Record) {
	t.Helper()
	l, first, err := Create(root, Session{Folder: "/src/garden", System: "You garden."})
	if err != nil {
		t.Fatal(err)
	}
	defer closeLog(t, l)
	records := []Record{first}
	for _, b := range []Body{
		Options{Model: "gardener-1"},
		Turn{Turn: 1},
		Input{Text: "Water the \"roses\"\nand the thyme ☘"},
		Request{Bytes: 10, For: "turn"},
		Reply{Request: 5, Text: "On it.", Calls: []Call{{Call: "c1", ID: "x"}, {Call: "c2", ID: "y"}}},
		Result{Call: "c1", How: HowEnded, Exit: new(0), Text: "wet"},
		Result{Call: "c2", How: HowNotRun, Text: "[not run]"},
		End{Turn: 1, How: "stopped"},
		Rewind{To: 3},
	} {
		records = append(records, appendTo(t, l, b))
	}
	return l.Dir(), records
}

func appendTo(t *testing.T, l *Log, b Body) Record {
	t.Helper()
	r, err := l.Append(b)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func open(t *testing.T, dir string) (*Log, []Record) {
	t.Helper()
	l, records, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeLog(t, l) })
	return l, records
}

func closeLog(t *testing.T, l *Log) {
	t.Helper()
	if err := l.Close(); err != nil && !errors.Is(err, fs.ErrClosed) {
		t.Error(err)
	}
}

func readFile(t *testing.T, dir string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, fileName))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func writeFile(t *testing.T, dir string, data []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, fileName), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestWhatIsReadIsWhatWasWritten(t *testing.T) {
	root := filepath.Join(t.TempDir(), "home", "sessions")
	dir, written := newChat(t, root)
	l, read := open(t, dir)
	if !reflect.DeepEqual(read, written) {
		t.Errorf("wrote %+v\nread %+v", written, read)
	}
	if err := l.ReadOnly(); err != nil {
		t.Error(err)
	}
	if s := read[0].Body.(Session); s.V != Version || s.ID != filepath.Base(dir) {
		t.Errorf("the session is %+v in %s", s, dir)
	}
	if l.Calls() != 2 {
		t.Errorf("%d calls, though a rewound one counts too", l.Calls())
	}
	if r := appendTo(t, l, Turn{Turn: 2}); r.N != 11 {
		t.Errorf("numbering goes on with %d", r.N)
	}
	for path, want := range map[string]fs.FileMode{
		root: 0o700, dir: 0o700, filepath.Join(dir, "out"): 0o700, filepath.Join(dir, "img"): 0o700,
		filepath.Join(dir, fileName): 0o600,
	} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s has the mode %v", path, info.Mode())
		}
	}
}

// A crash can cut the file at any byte. Whatever is left opens, has every
// whole record, and can go on.
func TestCutAnywhere(t *testing.T) {
	root := t.TempDir()
	whole, records := newChat(t, root)
	data := readFile(t, whole)
	for size := range len(data) + 1 {
		writeFile(t, whole, data[:size])
		l, read, err := Open(whole)
		if err != nil {
			t.Fatalf("cut at %d: %v", size, err)
		}
		lines := bytes.Count(data[:size], []byte("\n"))
		if len(read) != lines || lines > 0 && !reflect.DeepEqual(read, records[:lines]) {
			t.Fatalf("cut at %d: read %+v", size, read)
		}
		if got := readFile(t, whole); !bytes.Equal(got, data[:size]) {
			t.Fatalf("cut at %d: reading changed the file", size)
		}
		if err := l.Repair(); err != nil {
			t.Fatalf("cut at %d: %v", size, err)
		}
		r, err := l.Append(Turn{Turn: 9})
		if lines == 0 {
			if l.ReadOnly() == nil || err == nil {
				t.Fatalf("cut at %d: a chat without a first line took a record", size)
			}
		} else if err != nil || r.N != int64(lines+1) {
			t.Fatalf("cut at %d: the next record is %+v, %v", size, r, err)
		}
		closeLog(t, l)
		if lines == 0 {
			continue
		}
		again, read, err := Open(whole)
		if err != nil || len(read) != lines+1 || !reflect.DeepEqual(read[lines], r) {
			t.Fatalf("cut at %d: after going on: %+v, %v", size, read, err)
		}
		closeLog(t, again)
	}
}

func TestBrokenLineOpensForReadingUpToIt(t *testing.T) {
	dir, records := newChat(t, t.TempDir())
	data := readFile(t, dir)
	lines := bytes.SplitAfter(data, []byte("\n"))
	lines[4] = []byte("\x00\x00 garbage\n")
	data = bytes.Join(lines, nil)
	writeFile(t, dir, data)

	l, read := open(t, dir)
	if !reflect.DeepEqual(read, records[:4]) {
		t.Errorf("read %+v", read)
	}
	if err := l.ReadOnly(); err == nil || !strings.Contains(err.Error(), "line 5") {
		t.Errorf("the reason is %v", err)
	}
	if _, err := l.Append(End{}); err == nil {
		t.Error("a broken chat took a record")
	}
	if err := l.Repair(); err != nil {
		t.Error(err)
	}
	if got := readFile(t, dir); !bytes.Equal(got, data) {
		t.Error("a chat that can only be read was changed")
	}
}

func TestNewerVersionIsOnlyRead(t *testing.T) {
	dir, _ := newChat(t, t.TempDir())
	data := bytes.Replace(readFile(t, dir), []byte(`"v":1`), []byte(`"v":2`), 1)
	writeFile(t, dir, data)
	l, read := open(t, dir)
	if len(read) != 10 {
		t.Errorf("read %d records", len(read))
	}
	if err := l.ReadOnly(); err == nil || !strings.Contains(err.Error(), "newer version") {
		t.Errorf("the reason is %v", err)
	}
	if _, err := l.Append(End{}); err == nil {
		t.Error("a chat of a newer version took a record")
	}
}

// The first line of a later format may not fit at all. What fits is enough
// to say so and to list the chat.
func TestNewerVersionWithAnotherFirstLine(t *testing.T) {
	root := t.TempDir()
	dir, records := newChat(t, root)
	_, rest, _ := bytes.Cut(readFile(t, dir), []byte("\n"))
	first := `{"n":1,"t":"2026-12-24T12:00:00Z","k":"session","tool":[],"system":[{"text":"You garden."}],"v":2,"id":"a","folder":"/src/garden"}`
	writeFile(t, dir, append([]byte(first+"\n"), rest...))
	l, read := open(t, dir)
	if err := l.ReadOnly(); err == nil || !strings.Contains(err.Error(), "newer version") {
		t.Errorf("the reason is %v", err)
	}
	if len(read) != 10 || !reflect.DeepEqual(read[1:], records[1:]) {
		t.Errorf("read %+v", read)
	}
	infos, err := List(root, "/src/garden")
	if err != nil || len(infos) != 1 || infos[0].ID != "a" {
		t.Errorf("listed as %+v, %v", infos, err)
	}
}

func TestUnknownKindIsKept(t *testing.T) {
	dir, _ := newChat(t, t.TempDir())
	data := append(readFile(t, dir), `{"n":11,"t":"2026-12-24T12:00:00Z","k":"weather","rain":true}`+"\n"...)
	writeFile(t, dir, data)
	l, read := open(t, dir)
	if got := read[10].Body; got != (Unknown{Kind: "weather"}) {
		t.Errorf("read %+v", got)
	}
	if r := appendTo(t, l, Turn{Turn: 2}); r.N != 12 {
		t.Errorf("the next record has the number %d", r.N)
	}
	if got := readFile(t, dir); !bytes.HasPrefix(got, data) {
		t.Error("the unknown record is gone")
	}
}

func TestAnotherProgramWrote(t *testing.T) {
	dir, _ := newChat(t, t.TempDir())
	data := readFile(t, dir)
	line := []byte(`{"n":11,"t":"2026-12-24T12:00:00Z","k":"turn","turn":2}` + "\n")
	writeFile(t, dir, append(bytes.Clone(data), line[:9]...))
	l, _ := open(t, dir)
	if _, err := l.Append(End{}); !errors.Is(err, errTorn) {
		t.Errorf("before Repair, Append says %v", err)
	}
	// What looked half written was only being written.
	writeFile(t, dir, append(bytes.Clone(data), line...))
	if err := l.Repair(); !errors.Is(err, errChanged) {
		t.Errorf("Repair says %v", err)
	}
	if _, err := l.Append(End{}); !errors.Is(err, errChanged) {
		t.Errorf("Append says %v", err)
	}
	if _, read := open(t, dir); len(read) != 11 {
		t.Errorf("%d records are left", len(read))
	}
}

func TestRepairLeavesAWholeLogAlone(t *testing.T) {
	dir, _ := newChat(t, t.TempDir())
	path := filepath.Join(dir, fileName)
	old := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	l, _ := open(t, dir)
	if err := l.Repair(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(old) {
		t.Errorf("the chat looks changed at %v", info.ModTime())
	}
}

// badDisk is a file on a disk that is full.
type badDisk struct {
	*os.File

	writeErr, syncErr, truncateErr error
	syncs                          int
}

func (d *badDisk) WriteAt(p []byte, at int64) (int, error) {
	if d.writeErr == nil {
		return d.File.WriteAt(p, at)
	}
	n, err := d.File.WriteAt(p[:len(p)/2], at)
	return n, errors.Join(err, d.writeErr)
}

func (d *badDisk) Sync() error {
	d.syncs++
	return d.syncErr
}

func (d *badDisk) Truncate(size int64) error {
	if d.truncateErr != nil {
		return d.truncateErr
	}
	return d.File.Truncate(size)
}

func openOnBadDisk(t *testing.T, dir string) (*Log, *badDisk) {
	t.Helper()
	l, _ := open(t, dir)
	disk := &badDisk{File: l.f.(*os.File)}
	l.f = disk
	return l, disk
}

var diskFailures = map[string]func(*badDisk){
	"write": func(d *badDisk) { d.writeErr = syscall.ENOSPC },
	"sync":  func(d *badDisk) { d.syncErr = syscall.ENOSPC },
}

func TestFailedWriteLeavesWholeRecords(t *testing.T) {
	for what, fail := range diskFailures {
		dir, _ := newChat(t, t.TempDir())
		before := readFile(t, dir)
		l, disk := openOnBadDisk(t, dir)
		fail(disk)
		if _, err := l.Append(Input{Text: "More roses"}); !errors.Is(err, syscall.ENOSPC) {
			t.Errorf("%s: the error is %v", what, err)
		}
		if got := readFile(t, dir); !bytes.Equal(got, before) {
			t.Errorf("%s: the file ends with %q", what, got[len(before):])
		}
		disk.writeErr, disk.syncErr = nil, nil
		if r := appendTo(t, l, Input{Text: "More roses"}); r.N != 11 {
			t.Errorf("%s: the next record has the number %d", what, r.N)
		}
	}
}

// failWithoutCut makes an Append fail in a way that leaves some of its line
// in the file, or all of it if only the sync fails.
func failWithoutCut(t *testing.T, dir string, fail func(*badDisk)) *Log {
	t.Helper()
	before := readFile(t, dir)
	l, disk := openOnBadDisk(t, dir)
	fail(disk)
	disk.truncateErr = syscall.EIO
	for range 2 {
		if _, err := l.Append(End{Turn: 2, How: "a long word to be cut"}); err == nil {
			t.Fatal("a full disk took a record")
		}
	}
	if len(readFile(t, dir)) == len(before) {
		t.Fatal("nothing was left in the file")
	}
	disk.writeErr, disk.syncErr, disk.truncateErr = nil, nil, nil
	return l
}

func TestFailedCutIsMadeUpFor(t *testing.T) {
	for what, fail := range diskFailures {
		for _, repair := range []bool{false, true} {
			dir, _ := newChat(t, t.TempDir())
			l := failWithoutCut(t, dir, fail)
			if repair {
				if err := l.Repair(); err != nil {
					t.Errorf("%s: Repair says %v", what, err)
				}
			}
			appendTo(t, l, End{})
			if again, read := open(t, dir); len(read) != 11 || again.ReadOnly() != nil {
				t.Errorf("%s: %d records, %v", what, len(read), again.ReadOnly())
			}
		}
	}
}

func TestFailedCutSparesAnotherProgram(t *testing.T) {
	for what, fail := range diskFailures {
		dir, _ := newChat(t, t.TempDir())
		l := failWithoutCut(t, dir, fail)
		other, _ := open(t, dir)
		if err := other.Repair(); err != nil {
			t.Fatal(err)
		}
		appendTo(t, other, Input{Text: "From the other program"})
		data := readFile(t, dir)
		if _, err := l.Append(Turn{Turn: 3}); !errors.Is(err, errChanged) {
			t.Errorf("%s: Append says %v", what, err)
		}
		if err := l.Repair(); !errors.Is(err, errChanged) {
			t.Errorf("%s: Repair says %v", what, err)
		}
		if got := readFile(t, dir); !bytes.Equal(got, data) {
			t.Errorf("%s: the other program's record became %q", what, got)
		}
	}
}

func TestSyncsWhatMustNotBeLost(t *testing.T) {
	dir, _ := newChat(t, t.TempDir())
	l, disk := openOnBadDisk(t, dir)
	for _, c := range []struct {
		body Body
		want int
	}{
		{Turn{}, 0},
		{Input{Text: "Hello"}, 1},
		{Request{}, 0},
		{Reply{Text: "Hello"}, 0},
		{Reply{Calls: []Call{{Call: "c3"}}}, 1},
		{Command{Call: "c3"}, 0},
		{Result{Call: "c3"}, 0},
		{Rewind{To: 1}, 1},
		{End{}, 1},
	} {
		disk.syncs = 0
		appendTo(t, l, c.body)
		if disk.syncs != c.want {
			t.Errorf("%s was synced %d times", c.body.kind(), disk.syncs)
		}
	}
}

func TestList(t *testing.T) {
	root := t.TempDir()
	if infos, err := List(filepath.Join(root, "none"), ""); err != nil || infos != nil {
		t.Errorf("without a folder: %v, %v", infos, err)
	}
	old, _ := newChat(t, root)
	fork, first, err := Create(root, Session{Folder: "/src/shed", From: &From{ID: filepath.Base(old), At: 3}})
	if err != nil {
		t.Fatal(err)
	}
	defer closeLog(t, fork)
	appendTo(t, fork, Input{Notes: []string{"<note>no title</note>"}})
	appendTo(t, fork, Input{Text: strings.Repeat("é", 300)})
	newer := time.Now().Add(time.Minute).Truncate(time.Second)
	if err := os.Chtimes(filepath.Join(fork.Dir(), fileName), newer, newer); err != nil {
		t.Fatal(err)
	}
	// Three that are no chats yet or any more.
	for name, data := range map[string]string{"empty": "", "torn": `{"n":1`, "odd": "what\n"} {
		if err := os.Mkdir(filepath.Join(root, name), 0o700); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(root, name), []byte(data))
	}

	infos, err := List(root, "")
	if err != nil || len(infos) != 2 {
		t.Fatalf("%+v, %v", infos, err)
	}
	want := Info{
		ID: filepath.Base(fork.Dir()), Folder: "/src/shed", From: filepath.Base(old),
		Title: strings.Repeat("é", 100), Created: first.Time, Updated: newer,
	}
	if !infos[0].Updated.Equal(newer) {
		t.Errorf("updated %v, want %v", infos[0].Updated, newer)
	}
	infos[0].Updated = newer
	if infos[0] != want {
		t.Errorf("got %+v\nwant %+v", infos[0], want)
	}
	if got := infos[1].Title; got != `Water the "roses" and the thyme ☘` {
		t.Errorf("the title is %q", got)
	}
	infos, err = List(root, "/src/garden")
	if err != nil || len(infos) != 1 || infos[0].Folder != "/src/garden" {
		t.Errorf("of one folder: %+v, %v", infos, err)
	}
}
