package log

import (
	"errors"
	"io"
	"time"

	"golang.org/x/sys/unix"
)

// maxMark is how long a write waits for the readers. One that was suspended in
// its short lock would hold it up for as long as that takes.
const maxMark = 100 * time.Millisecond

// markPending marks the first byte that could still be rolled back. The chat
// lock excludes other writers for the turn, and this shorter one is for readers.
// Open file description locks also distinguish two harnesses in the same process.
//
// False means that there is no mark, because of a reader or since the file system
// knows no such locks.
func markPending(f file, start int64) bool {
	for began := time.Now(); ; time.Sleep(time.Millisecond) {
		err := lockRange(f, setLock, &unix.Flock_t{Type: unix.F_WRLCK, Start: start})
		if !errors.Is(err, unix.EAGAIN) || time.Since(began) >= maxMark {
			return err == nil
		}
	}
}

// put writes a line in its place. Without a mark a reader takes every whole line
// for good, so the line gets its end only when the disk has the rest.
func put(f file, line []byte, at int64, sync, marked bool) error {
	if end := len(line) - 1; sync && !marked {
		if _, err := f.WriteAt(line[:end], at); err != nil {
			return err
		}
		if err := f.Sync(); err != nil {
			return err
		}
		line, at = line[end:], at+int64(end)
	}
	if _, err := f.WriteAt(line, at); err != nil || !sync {
		return err
	}
	return f.Sync()
}

// unlock is only for who has the lock.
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
// tells us where to stop, without waiting for the disk. Where the file system
// knows no such locks there is no mark to miss.
func snapshot(f file, from int64) (*io.SectionReader, error) {
	for {
		region := unix.Flock_t{Type: unix.F_RDLCK}
		err := lockRange(f, setLock, &region)
		if errors.Is(err, unix.EAGAIN) {
			if err := lockRange(f, inspectLock, &region); err != nil {
				return nil, err
			}
			if region.Type == unix.F_WRLCK {
				return io.NewSectionReader(f, from, max(0, region.Start-from)), nil
			}
			continue // the writer finished between the two calls
		}
		info, statErr := f.Stat()
		if err == nil {
			unlock(f)
		}
		if statErr != nil {
			return nil, statErr
		}
		return io.NewSectionReader(f, from, max(0, info.Size()-from)), nil
	}
}
