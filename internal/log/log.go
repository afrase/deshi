package log

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const fileName = "log.jsonl"

// errChanged means the file isn't as it was read: another program wrote to
// it. Going on would give two records the same number.
var errChanged = errors.New("the log has changed since it was read")

// Log is one chat's file, open for reading and adding. It is not safe for
// concurrent use, and it holds no lock: that only one program adds to a
// chat is up to the caller.
type Log struct {
	dir      string
	f        file
	lines    counter
	readOnly error
	torn     bool // a failed write may have left bytes after lines.size
}

// file is what a log needs of an *os.File. A test puts a full disk here.
type file interface {
	io.ReaderAt
	io.WriterAt
	io.Closer
	Stat() (fs.FileInfo, error)
	Sync() error
	Truncate(size int64) error
}

// counter is how far a log has been read or written.
type counter struct {
	n     int64 // records
	size  int64 // bytes, up to the last whole line
	calls int   // commands asked for
}

func (c *counter) add(r Record, line []byte) {
	c.n++
	c.size += int64(len(line))
	if reply, ok := r.Body.(Reply); ok {
		c.calls += len(reply.Calls)
	}
}

// Create makes a new chat's folder in root and writes its first line. It
// sets the version and the id of s.
func Create(root string, s Session) (*Log, Record, error) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, Record{}, err
	}
	s.V = Version
	var dir string
	for {
		s.ID = time.Now().UTC().Format("20060102-150405") + "-" + strings.ToLower(rand.Text()[:4])
		dir = filepath.Join(root, s.ID)
		err := os.Mkdir(dir, 0o700)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, Record{}, err
		}
	}
	l, r, err := begin(dir, s)
	if err != nil {
		return nil, Record{}, errors.Join(err, os.RemoveAll(dir))
	}
	return l, r, nil
}

// begin fills a new chat's folder.
func begin(dir string, s Session) (*Log, Record, error) {
	for _, sub := range []string{"out", "img"} {
		if err := os.Mkdir(filepath.Join(dir, sub), 0o700); err != nil {
			return nil, Record{}, err
		}
	}
	//nolint:gosec // the caller's own folder of chats
	f, err := os.OpenFile(filepath.Join(dir, fileName), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, Record{}, err
	}
	l := &Log{dir: dir, f: f}
	r, err := l.Append(s)
	if err != nil {
		return nil, Record{}, errors.Join(err, f.Close())
	}
	return l, r, nil
}

// Open reads the chat in dir and changes nothing. A half-written last line
// is left out, since another program may be writing it right now. At a
// broken line it stops: the chat then has the records before that line,
// and ReadOnly says why.
func Open(dir string) (*Log, []Record, error) {
	//nolint:gosec // the caller's own folder of chats
	f, err := os.OpenFile(filepath.Join(dir, fileName), os.O_RDWR, 0)
	if err != nil {
		return nil, nil, err
	}
	records, lines, err := readAll(f)
	broken, isBroken := errors.AsType[brokenError](err)
	if err != nil && !isBroken {
		return nil, nil, errors.Join(err, f.Close())
	}
	l := &Log{dir: dir, f: f, lines: lines}
	switch {
	case len(records) > 0 && versionOf(records[0]) > Version:
		// This comes first: a newer format may well look broken from here.
		l.readOnly = fmt.Errorf("a newer version wrote it (format %d, this one knows %d)", versionOf(records[0]), Version)
	case isBroken:
		l.readOnly = broken
	case len(records) == 0:
		l.readOnly = errors.New("its first line is missing")
	}
	return l, records, nil
}

// readAll reads the whole lines of a log. With a brokenError it gives those
// before the broken one.
func readAll(f io.Reader) ([]Record, counter, error) {
	lines := newScanner(f)
	var records []Record
	for {
		r, err := lines.next()
		if errors.Is(err, io.EOF) {
			return records, lines.counter, nil
		}
		if err != nil {
			return records, lines.counter, err
		}
		records = append(records, r)
	}
}

func versionOf(first Record) int {
	s, ok := first.Body.(Session)
	if !ok {
		return 0
	}
	return s.V
}

// ReadOnly says why nothing can be added to the chat, or nil.
func (l *Log) ReadOnly() error { return l.readOnly }

// Dir is the chat's folder.
func (l *Log) Dir() string { return l.dir }

// Calls counts the commands asked for so far, those in a part that was
// rewound included. So the next one's id is new, and so is its file.
func (l *Log) Calls() int { return l.lines.calls }

// Close closes the file.
func (l *Log) Close() error { return l.f.Close() }

// Repair cuts off a half-written last line. Only the program that holds
// the chat's lock may call it. A chat that can only be read stays as it is.
func (l *Log) Repair() error {
	if l.readOnly != nil {
		return nil //nolint:nilerr // a reason that Open gave, not a failure here
	}
	info, err := l.f.Stat()
	if err != nil {
		return err
	}
	tail := make([]byte, max(0, info.Size()-l.lines.size))
	if _, err := l.f.ReadAt(tail, l.lines.size); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if info.Size() < l.lines.size || bytes.IndexByte(tail, '\n') >= 0 {
		return errChanged
	}
	return l.f.Truncate(l.lines.size)
}

// Append writes a record and returns it as it will be read back. If the
// write fails, the file is cut back to the last whole record.
func (l *Log) Append(b Body) (Record, error) {
	if l.readOnly != nil {
		return Record{}, fmt.Errorf("the chat can only be read: %w", l.readOnly)
	}
	line, err := encode(Record{N: l.lines.n + 1, Time: time.Now().UTC().Truncate(time.Millisecond), Body: b})
	if err != nil {
		return Record{}, err
	}
	r, err := decode(line, l.lines.n+1)
	if err != nil {
		return Record{}, fmt.Errorf("a record that could not be read back: %w", err)
	}
	if err := l.write(line, durable(r.Body)); err != nil {
		return Record{}, fmt.Errorf("could not write the chat: %w", err)
	}
	l.lines.add(r, line)
	return r, nil
}

func (l *Log) write(line []byte, sync bool) error {
	if l.torn {
		if err := l.f.Truncate(l.lines.size); err != nil {
			return err
		}
		l.torn = false
	}
	info, err := l.f.Stat()
	if err != nil {
		return err
	}
	if info.Size() != l.lines.size {
		return errChanged
	}
	_, err = l.f.WriteAt(line, l.lines.size)
	if err == nil && sync {
		err = l.f.Sync()
	}
	if err == nil {
		return nil
	}
	if cut := l.f.Truncate(l.lines.size); cut != nil {
		l.torn = true // the next write tries again
		return errors.Join(err, cut)
	}
	return err
}

// durable says which records have to be on the disk before the harness
// goes on: what a user said, what is about to be done, and how it ended.
func durable(b Body) bool {
	switch b := b.(type) {
	case Session, Input, Rewind, End:
		return true
	case Reply:
		return len(b.Calls) > 0
	default:
		return false
	}
}

// scanner reads a log's lines in order.
type scanner struct {
	counter

	r *bufio.Reader
}

// brokenError is a whole line that is no record.
type brokenError struct {
	line int64
	err  error
}

func (e brokenError) Error() string { return fmt.Sprintf("its line %d is broken: %v", e.line, e.err) }

func newScanner(r io.Reader) *scanner { return &scanner{r: bufio.NewReader(r)} }

// next gives the next record. It ends with io.EOF, also before a line that
// has no end yet, or with a brokenError.
func (s *scanner) next() (Record, error) {
	line, err := s.r.ReadBytes('\n')
	if err != nil {
		return Record{}, err
	}
	r, err := decode(line, s.n+1)
	if err != nil {
		return Record{}, brokenError{s.n + 1, err}
	}
	s.add(r, line)
	return r, nil
}
