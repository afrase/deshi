package shell

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	maxPipe = 1 << 20 // the most a pipe holds on either system
	spare   = 1 << 20 // what a long output gives back when it has filled the disk
)

// sink copies what a command writes from a pipe to its file. The command
// doesn't get the file itself: on Linux `echo no yeast > /dev/stderr` opens
// anew what stands behind it, which would empty the file.
type sink struct {
	file  *os.File
	pipe  *os.File
	conn  syscall.RawConn // the pipe's
	limit int64           // the most the file may hold

	full   chan struct{} // closed when no more can be kept
	reason string        // why; set before full is closed

	mu  sync.Mutex // held from a read of the pipe to the end of its write
	buf []byte
}

// newSink makes the file and gives the end of the pipe to write to.
func newSink(path string) (*sink, *os.File, error) {
	// Never opened over an old file: two chats may share that one. Append,
	// so there is no hole in it if someone empties the file of a server.
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR|os.O_APPEND, 0o600) //nolint:gosec // the caller's own path
	if err != nil {
		return nil, nil, err
	}
	s := &sink{file: file, limit: maxOutput, full: make(chan struct{}), buf: make([]byte, 64<<10)}
	pipe, in, err := os.Pipe()
	if err == nil {
		s.pipe = pipe
		s.conn, err = pipe.SyscallConn()
	}
	if err != nil {
		s.discard()
		return nil, nil, err
	}
	return s, in, nil
}

// discard is for a command that did not start.
func (s *sink) discard() {
	if s.pipe != nil {
		_ = s.pipe.Close()
	}
	_ = s.file.Close()
	_ = os.Remove(s.file.Name()) //nolint:gosec // the caller's own path
}

// run copies until nobody holds the other end. That may be long after gone:
// a program that left the session would die of a closed pipe.
func (s *sink) run(gone <-chan struct{}) {
	defer func() {
		if p := recover(); p != nil {
			s.mu.Lock()
			s.fail(fmt.Sprintf("an internal error: %v", p))
			s.mu.Unlock()
		}
		_ = s.pipe.Close()
		<-gone
		_ = s.file.Close()
	}()
	// Read waits for more each time the function says false.
	_ = s.conn.Read(func(fd uintptr) bool {
		for {
			if n, over := s.move(fd); n == 0 {
				return over
			}
		}
	})
}

// drain returns when all that was written before the call is in the file.
// It doesn't wait for the pipe to close, and has an end also when someone
// goes on writing.
func (s *sink) drain() {
	_ = s.conn.Control(func(fd uintptr) {
		for moved := 0; moved < maxPipe; {
			n, _ := s.move(fd)
			if n == 0 {
				return
			}
			moved += n
		}
	})
}

// move copies one piece and gives its size: 0 when the pipe is empty, and
// then over says if it is closed too.
func (s *sink) move(fd uintptr) (n int, over bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		n, err := unix.Read(int(fd), s.buf)
		switch {
		case errors.Is(err, unix.EINTR):
			continue
		case errors.Is(err, unix.EAGAIN):
			return 0, false
		case err != nil || n == 0:
			return 0, true
		}
		s.keep(s.buf[:n])
		return n, false
	}
}

// keep writes data to the file. Once that has failed the rest is dropped, so
// that nobody hangs on a pipe that isn't read.
func (s *sink) keep(data []byte) {
	if s.reason != "" {
		return
	}
	room := max(0, s.limit-s.size())
	fits := data[:min(int64(len(data)), room)]
	_, err := s.file.Write(fits)
	switch {
	case errors.Is(err, unix.ENOSPC), errors.Is(err, unix.EDQUOT):
		// Someone must still be able to write this down and make room.
		if size := s.size(); size > 2*spare {
			_ = s.file.Truncate(size - spare)
		}
		s.fail("the disk is full")
	case err != nil:
		s.fail("its output could not be written: " + plain(err))
	case len(fits) < len(data):
		s.fail(fmt.Sprintf("its output passed %d MiB", s.limit>>20))
	}
}

func (s *sink) fail(reason string) {
	if s.reason == "" {
		s.reason = reason
		close(s.full)
	}
}

func (s *sink) size() int64 {
	info, err := s.file.Stat() // not by name: the command may have removed it
	if err != nil {
		return 0
	}
	return info.Size()
}
