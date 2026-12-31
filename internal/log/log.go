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

// errTorn means that Repair didn't come before Append.
var errTorn = errors.New("its last line is half written and has to be cut off first")

// Log is one chat's file, open for reading and adding. It is not safe for
// concurrent use. The caller holds the chat lock while adding records.
type Log struct {
	dir      string
	f        file
	lines    counter
	seen     int64 // bytes of the file that Open looked at
	readOnly error
	failed   []byte // the line of a failed write, if some of it may still be in the file
}

// file is what a log needs of an *os.File. A test puts a full disk here.
type file interface {
	io.ReaderAt
	io.WriterAt
	io.Closer
	Fd() uintptr
	Stat() (fs.FileInfo, error)
	Sync() error
	Truncate(size int64) error
}

// counter is how far a log has been read or written.
type counter struct {
	n     int64 // records
	size  int64 // bytes, up to the last whole line
	calls int   // calls asked for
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
		s.ID = newID()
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

func newID() string {
	return time.Now().UTC().Format("20060102-150405") + "-" + strings.ToLower(rand.Text()[:4])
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
//
// To add to the chat, take its lock, then call Repair, then Append.
func Open(dir string) (*Log, []Record, error) {
	//nolint:gosec // the caller's own folder of chats
	f, err := os.OpenFile(filepath.Join(dir, fileName), os.O_RDWR, 0)
	if err != nil {
		return nil, nil, err
	}
	prefix, err := snapshot(f, 0)
	if err != nil {
		return nil, nil, errors.Join(err, f.Close())
	}
	records, lines, err := readAll(prefix)
	broken, isBroken := errors.AsType[brokenError](err)
	if err != nil && !isBroken {
		return nil, nil, errors.Join(err, f.Close())
	}
	l := &Log{dir: dir, f: f, lines: lines, seen: prefix.Size()}
	switch {
	case len(records) > 0 && versionOf(records[0]) > Version:
		// This comes first: a newer format may well look broken from here,
		// also in the rest of its first line.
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

// Seen gives the size that the file had for Open, with a last line that is torn or
// broken. What another program was just adding doesn't count, so the file has
// another size once that is there.
func (l *Log) Seen() int64 { return l.seen }

// Calls counts the calls asked for so far, those in a part that was
// rewound included. So the next one's id is new, and so is its file.
func (l *Log) Calls() int { return l.lines.calls }

// Close closes the file.
func (l *Log) Close() error { return l.f.Close() }

// Repair cuts off a half-written last line. Only the program that holds
// the chat's lock may call it. A chat that can only be read stays as it is,
// and so does a whole one, down to the time it was last changed.
func (l *Log) Repair() error {
	if l.readOnly != nil {
		return nil //nolint:nilerr // a reason that Open gave, not a failure here
	}
	tail, err := l.tail()
	if err != nil || len(tail) == 0 {
		return err
	}
	if !bytes.HasPrefix(l.failed, tail) && bytes.IndexByte(tail, '\n') >= 0 {
		return errChanged
	}
	return l.f.Truncate(l.lines.size)
}

// tail gives what the file has after the last record that is known here.
func (l *Log) tail() ([]byte, error) {
	info, err := l.f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() < l.lines.size {
		return nil, errChanged
	}
	tail := make([]byte, info.Size()-l.lines.size)
	_, err = l.f.ReadAt(tail, l.lines.size)
	return tail, err
}

// Append writes a record and returns it as it will be read back. If the
// write fails, the file is cut back to the last whole record. It refuses if
// the file has more than was read: a half-written line that Repair has not
// cut off, or what another program added.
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
	marked := markPending(l.f, l.lines.size)
	if marked {
		defer unlock(l.f)
	}
	tail, err := l.tail()
	switch {
	case err != nil:
		return err
	case len(tail) == 0:
	case bytes.HasPrefix(l.failed, tail):
		// Only our own leftover may go. After a failed write another
		// program may have worked in the chat.
		if err := l.f.Truncate(l.lines.size); err != nil {
			return err
		}
	case bytes.IndexByte(tail, '\n') < 0:
		return errTorn
	default:
		return errChanged
	}
	l.failed = nil
	if err = put(l.f, line, l.lines.size, sync, marked); err == nil {
		return nil
	}
	if cut := l.f.Truncate(l.lines.size); cut != nil {
		l.failed = line // the next write tries again
		return errors.Join(err, cut)
	}
	return err
}

// durable says which records have to be on the disk before the harness
// goes on: what a user said, what is about to be done, and how it ended.
func durable(b Body) bool {
	switch b := b.(type) {
	case Session, Input, Rewind, End, Command:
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

	r    *bufio.Reader
	long bytes.Buffer // the last line that didn't fit in r's buffer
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
	line, err := s.line()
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

// line gives the next line, or what there is of it beside an error. The next
// call overwrites it. That is safe because decode copies all that it keeps.
func (s *scanner) line() ([]byte, error) {
	part, err := s.r.ReadSlice('\n')
	if !errors.Is(err, bufio.ErrBufferFull) {
		return part, err
	}
	s.long.Reset()
	for errors.Is(err, bufio.ErrBufferFull) {
		s.long.Write(part)
		part, err = s.r.ReadSlice('\n')
	}
	s.long.Write(part)
	return s.long.Bytes(), err
}
