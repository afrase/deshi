package log

import (
	"bufio"
	"errors"
	"io"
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
func (r *Reader) Next() (Record, error) {
	record, err := r.lines.next()
	if !errors.Is(err, io.EOF) {
		return record, err
	}
	// What was read of a half-written line has to be read again.
	if _, err := r.f.Seek(r.lines.size, io.SeekStart); err != nil {
		return Record{}, err
	}
	r.lines.r = bufio.NewReader(r.f)
	return Record{}, io.EOF
}

// Close closes the file.
func (r *Reader) Close() error { return r.f.Close() }
