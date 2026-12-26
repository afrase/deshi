package log

import (
	"errors"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// The chat lock excludes other writers for the turn. This shorter lock
// marks the first byte that could still be rolled back. Open file description
// locks also distinguish two harnesses in the same process.
func markPending(f file, start int64) error {
	return lockRange(f, waitLock, &unix.Flock_t{Type: unix.F_WRLCK, Start: start})
}

func unlock(f file) {
	// An append that succeeded must never be reported as failed. Closing
	// the file also releases the lock.
	_ = lockRange(f, setLock, &unix.Flock_t{Type: unix.F_UNLCK})
}

func lockRange(f file, op int, region *unix.Flock_t) error {
	for {
		err := unix.FcntlFlock(f.Fd(), op, region)
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}

// snapshot bounds even buffered reads to the committed prefix. A reader
// only needs the lock for Stat. If a writer is syncing, its lock already
// tells us where to stop, without waiting for the disk.
func snapshot(f *os.File, from int64) (*io.SectionReader, error) {
	for {
		region := unix.Flock_t{Type: unix.F_RDLCK}
		err := lockRange(f, setLock, &region)
		if err == nil {
			info, err := f.Stat()
			unlock(f)
			if err != nil {
				return nil, err
			}
			return io.NewSectionReader(f, from, max(0, info.Size()-from)), nil
		}
		if !errors.Is(err, unix.EAGAIN) && !errors.Is(err, unix.EACCES) {
			return nil, err
		}
		if err := lockRange(f, inspectLock, &region); err != nil {
			return nil, err
		}
		if region.Type == unix.F_WRLCK {
			return io.NewSectionReader(f, from, max(0, region.Start-from)), nil
		}
		// The writer finished between the two calls. Try Stat again.
	}
}
