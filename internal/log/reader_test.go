package log

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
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
