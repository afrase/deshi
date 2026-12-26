package log

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"

	"github.com/afrase/deshi/internal/orderedjson"
)

const (
	lockName  = "lock"
	maxHolder = 64 << 10 // of the lock file that is read
)

// Holder says who works in a chat.
type Holder struct {
	Program string    `json:"program"`
	PID     int       `json:"pid"`
	Since   time.Time `json:"since"`
	Command string    `json:"command,omitempty"` // one that was left running there
}

// BusyError means that another Lock is held for the chat.
type BusyError struct{ Holder Holder }

func (e *BusyError) Error() string {
	if e.Holder.Program == "" {
		return "the chat is in use by another program"
	}
	return fmt.Sprintf("the chat is in use by %s, process %d", e.Holder.Program, e.Holder.PID)
}

// Lock is the right to add to a chat. The system takes it back when the
// program dies, however that happens.
type Lock struct {
	f      *os.File
	holder Holder
}

// Acquire takes the lock of the chat in dir. It doesn't wait: if somebody
// has it, the error is a *BusyError.
func Acquire(dir, program string) (*Lock, error) {
	f, err := grab(dir)
	if err != nil {
		return nil, err
	}
	l := &Lock{f: f, holder: Holder{Program: program, PID: os.Getpid(), Since: time.Now().UTC().Truncate(time.Millisecond)}}
	// The lock counts without a name in the file. On a full disk there is
	// none, and a chat can still be deleted.
	_ = l.write()
	return l, nil
}

// Probe gives a *BusyError if somebody has the lock.
func Probe(dir string) error {
	f, err := grab(dir)
	if err != nil {
		return err
	}
	return release(f)
}

func grab(dir string) (*os.File, error) {
	//nolint:gosec // the caller's own folder of chats
	f, err := os.OpenFile(filepath.Join(dir, lockName), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	for try := 0; ; try++ {
		err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		switch {
		case err == nil:
			return f, nil
		case errors.Is(err, unix.EINTR):
			continue
		case !errors.Is(err, unix.EWOULDBLOCK):
			return nil, errors.Join(fmt.Errorf("the chat can't be locked: %w", err), f.Close())
		}
		holder := readHolder(f)
		// Without a name it is somebody who has only just taken it, or a
		// Probe, which is over in a moment.
		if holder != (Holder{}) || try >= 20 {
			return nil, errors.Join(&BusyError{holder}, f.Close())
		}
		time.Sleep(time.Millisecond)
	}
}

// readHolder gives what it can: the file is only for people.
func readHolder(f *os.File) Holder {
	var h Holder
	// The first value counts. After it may stand the rest of a longer one.
	if json.NewDecoder(io.NewSectionReader(f, 0, maxHolder)).Decode(&h) != nil {
		return Holder{}
	}
	return h
}

// Tell writes down which command was left running; "" for none.
func (l *Lock) Tell(command string) error {
	if command == l.holder.Command {
		return nil
	}
	l.holder.Command = command
	return l.write()
}

func (l *Lock) write() error {
	line, err := orderedjson.Encode(l.holder)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	if _, err := l.f.WriteAt(line, 0); err != nil {
		return errors.Join(err, l.f.Truncate(0)) // what is there may name another program
	}
	return l.f.Truncate(int64(len(line)))
}

// Release gives the lock back.
func (l *Lock) Release() error { return release(l.f) }

// release also empties the file, so that nobody reads who had the lock
// before. The file stays: another program may have it open.
func release(f *os.File) error {
	return errors.Join(f.Truncate(0), unix.Flock(int(f.Fd()), unix.LOCK_UN), f.Close())
}
