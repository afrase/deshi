package log

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
)

// Reader reads a chat's records in order, also while more are added. It has
// a file of its own, so it may be used beside a Log.
type Reader struct {
	f     *os.File
	lines *scanner
}

// NewReader begins at the first record of the chat in dir.
func NewReader(dir string) (*Reader, error) {
	f, err := os.Open(filepath.Join(dir, fileName)) //nolint:gosec // the caller's own folder of chats
	if err != nil {
		return nil, err
	}
	return &Reader{f, newScanner(f)}, nil
}

// Next gives the next record, or io.EOF if there is none by now. Asked again
// later, it goes on from there.
//
// A line that was only half there is always read anew: its write may have
// failed and been cut off, with another line in its place by now. The two
// joined can even look like a record.
func (r *Reader) Next() (Record, error) {
	for try := 1; ; try++ {
		ahead, err := r.lines.r.Peek(r.lines.r.Buffered())
		if err != nil {
			return Record{}, err
		}
		if !bytes.Contains(ahead, []byte{'\n'}) {
			if err := r.again(); err != nil {
				return Record{}, err
			}
		}
		record, err := r.lines.next()
		// A long line takes several reads, and the cut may come between them.
		if _, broken := errors.AsType[brokenError](err); !broken || try == 2 {
			return record, err
		}
		if err := r.again(); err != nil {
			return Record{}, err
		}
	}
}

// again forgets what was read of the next line.
func (r *Reader) again() error {
	prefix, err := snapshot(r.f, r.lines.size)
	if err != nil {
		return err
	}
	r.lines.r.Reset(prefix)
	return nil
}

// Close closes the file.
func (r *Reader) Close() error { return r.f.Close() }
