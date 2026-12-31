package log

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestReaderFollowsAnOpenChat(t *testing.T) {
	dir, records := newChat(t, t.TempDir())
	r, err := NewReader(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close() //nolint:errcheck // it was only read
	rest := func(want ...Record) {
		t.Helper()
		var got []Record
		for {
			record, err := r.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, record)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got  %+v\nwant %+v", got, want)
		}
	}
	rest(records...)
	rest()
	l, _ := open(t, dir)
	rest(appendTo(t, l, Turn{Turn: 2}))

	// A line that is only half there comes when it is whole.
	line, err := encode(Record{N: int64(len(records) + 2), Body: End{Turn: 2}})
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, fileName), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close() //nolint:errcheck // the writes say it
	for i, half := range [][]byte{line[:20], line[20:]} {
		if _, err := f.Write(half); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			rest()
		}
	}
	rest(Record{N: int64(len(records) + 2), Body: End{Turn: 2}})
}

// A write that failed halfway is cut off, and another line takes its place.
// The reader may have the start of the first one already.
func TestReaderForgetsALineThatWasCutOff(t *testing.T) {
	dir, records := newChat(t, t.TempDir())
	path := filepath.Join(dir, fileName)
	next := int64(len(records) + 1)
	cut, err := encode(Record{N: next, Body: Turn{Turn: 7}})
	if err != nil {
		t.Fatal(err)
	}
	whole, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(whole, cut[:len(cut)-5]...), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := NewReader(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close() //nolint:errcheck // it was only read
	for range records {
		if _, err := r.Next(); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Truncate(path, int64(len(whole))); err != nil {
		t.Fatal(err)
	}
	l, _ := open(t, dir)
	want := appendTo(t, l, End{Turn: 2})
	if got, err := r.Next(); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v, want %+v", got, err, want)
	}
	if _, err := r.Next(); !errors.Is(err, io.EOF) {
		t.Errorf("then %v", err)
	}
}

// Half of a long line has gone through several reads when another long line
// takes its place.
func TestReaderForgetsALongLineThatWasCutOff(t *testing.T) {
	dir, records := newChat(t, t.TempDir())
	whole := readFile(t, dir)
	cut, err := encode(Record{N: int64(len(records) + 1), Body: Input{Text: strings.Repeat("rose ", 4000)}})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, append(whole, cut[:10_000]...))
	r, err := NewReader(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close() //nolint:errcheck // it was only read
	for range records {
		if _, err := r.Next(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("half a line gave %v", err)
	}
	if err := os.Truncate(filepath.Join(dir, fileName), int64(len(whole))); err != nil {
		t.Fatal(err)
	}
	l, _ := open(t, dir)
	want := appendTo(t, l, Input{Text: strings.Repeat("thyme ", 1000)})
	if got, err := r.Next(); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v, want %+v", got, err, want)
	}
	if _, err := r.Next(); !errors.Is(err, io.EOF) {
		t.Errorf("then %v", err)
	}
}

// The scanner reads a line over the one before. The record of that one must
// not change with it.
func TestRecordsOutliveTheirLines(t *testing.T) {
	l, first, err := Create(t.TempDir(), Session{Folder: "/src/garden"})
	if err != nil {
		t.Fatal(err)
	}
	defer closeLog(t, l)
	want := []Record{first}
	for _, size := range []int{10, 10_000} { // within the scanner's buffer, and beyond it
		for _, seed := range []string{"a", "b", "c"} {
			text := strings.Repeat(seed, size)
			raw := json.RawMessage(`{"seed":"` + text + `"}`)
			want = append(want, appendTo(t, l, Reply{Text: text, Raw: raw, Calls: []Call{{Call: "c1", Input: raw}}}))
		}
	}
	if _, got := open(t, l.Dir()); !reflect.DeepEqual(got, want) {
		t.Error("the records changed after they were read")
	}
}
