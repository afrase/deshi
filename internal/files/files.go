// Package files reads and changes the harness's own files, which any number of
// programs may use at once.
package files

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// between is how long Lock waits before it looks again.
const between = 20 * time.Millisecond

// Lock takes the lock at path, a file that is made with its folder if it isn't
// there. While somebody else has it, here or in another program, it waits, at
// most until ctx is done. The system takes the lock back when a program dies.
// The file stays: whoever removed it would let two in at once. What goroutines of
// one program share needs a mutex beside it, since Go knows nothing of this lock.
func Lock(ctx context.Context, path string) (unlock func(), err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil { //nolint:gosec // the caller's folder
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600) //nolint:gosec // a file of our own in the caller's folder
	if err != nil {
		return nil, err
	}
	how := unix.LOCK_EX
	if ctx.Done() != nil { // else the system can do the waiting
		how |= unix.LOCK_NB
	}
	for {
		err := unix.Flock(int(f.Fd()), how)
		switch {
		case err == nil:
			return func() { _ = f.Close() }, nil // which lets go of it
		case errors.Is(err, unix.EINTR):
			continue
		case !errors.Is(err, unix.EWOULDBLOCK):
			_ = f.Close()
			return nil, fmt.Errorf("%s can't be locked: %w", path, err)
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-time.After(between):
		}
	}
}

// Locked runs do while it has the lock at path, for which it waits as long as it
// takes. So it is for what is done at once.
//
//nolint:contextcheck // nobody has to be able to call off a wait that short
func Locked(path string, do func() error) error {
	unlock, err := Lock(context.Background(), path)
	if err != nil {
		return err
	}
	defer unlock()
	return do()
}

// ReadJSON leaves v as it is if there is no such file.
func ReadJSON(path string, v any) error {
	data, err := os.ReadFile(path) //nolint:gosec // a file of our own in the caller's folder
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("%s can't be read: %w", path, err)
	}
	return nil
}

// WriteJSON writes a file as people like to read it, with Replace.
func WriteJSON(path string, raw json.RawMessage) error {
	var b bytes.Buffer
	if err := json.Indent(&b, raw, "", "  "); err != nil {
		return err
	}
	b.WriteByte('\n')
	return Replace(path, b.Bytes())
}

// Replace puts a new file in the old one's place, so that a reader or a crash
// meets one of the two, whole. Only the user can read it.
func Replace(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*") // 0600
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}
