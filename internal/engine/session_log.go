package engine

import (
	"errors"
	"fmt"

	"github.com/afrase/deshi/internal/log"
)

// load takes the lock of a quiet chat, opens its log and reads it, and then
// writes what is owed or what a crash left out. No turn starts before that
// works. With an error nothing stays open.
func (s *Session) load() error {
	taken := s.lock == nil
	if taken {
		lock, err := log.Acquire(s.dir, s.h.config.Program)
		if err != nil {
			return busy(err)
		}
		s.lock = lock
	}
	err := s.read()
	if err == nil {
		err = s.pay()
	}
	if err == nil && taken {
		err = s.closeBooks()
	}
	if err != nil {
		s.unload()
	}
	return err
}

func (s *Session) read() error {
	l, records, err := log.Open(s.dir)
	if err != nil {
		return err
	}
	if why := l.ReadOnly(); why != nil {
		return errors.Join(fmt.Errorf("the chat can only be read: %w", why), l.Close())
	}
	if err := l.Repair(); err != nil {
		return errors.Join(err, l.Close())
	}
	s.log, s.records = l, records
	s.live.set(func() {
		s.live.ownership++
		s.live.n, s.live.ours = int64(len(records)), true
		s.live.options = pickOf(records)
	})
	return nil
}

// unload lets go of the log, unless a turn needs it, and of the lock, unless
// something is still to come.
func (s *Session) unload() {
	if s.turn != nil {
		return
	}
	if s.log != nil {
		if err := s.log.Close(); err != nil {
			s.h.config.Log.Warn("a chat's log could not be closed", "chat", s.id, "error", err)
		}
		s.log, s.records = nil, nil
	}
	if len(s.commands) == 0 && len(s.owed) == 0 {
		s.release()
	}
}

// free gives a *BusyError if another program works in the chat.
func (s *Session) free() error {
	if s.lock != nil {
		return nil
	}
	return busy(log.Probe(s.dir))
}

func (s *Session) release() {
	if s.lock == nil {
		return
	}
	size, _ := s.logSize() // 0 only has the next one who looks read it all
	s.live.set(func() {
		if s.live.ours { // else the log could not be read, and what is in it still has to be counted
			s.live.ours, s.live.size = false, size
		}
	})
	if err := s.lock.Release(); err != nil {
		s.h.config.Log.Warn("a chat's lock could not be let go of", "chat", s.id, "error", err)
	}
	s.lock = nil
}

// add writes a record.
func (s *Session) add(b log.Body) error {
	r, err := s.log.Append(b)
	if err != nil {
		return err
	}
	s.records = append(s.records, r)
	s.live.set(func() {
		s.live.n = r.N
		switch b.(type) {
		case log.Options:
			s.live.options = pickOf(s.records)
		case log.End:
			s.live.end = nil
		}
	})
	return nil
}

// settle writes a record that the chat needs to go on: the result of a call,
// the end of a command or of a turn. If that fails, it is owed.
func (s *Session) settle(b log.Body) error {
	s.owed = append(s.owed, b)
	return s.pay()
}

func (s *Session) pay() error {
	for len(s.owed) > 0 {
		if err := s.add(s.owed[0]); err != nil {
			return err
		}
		s.owed = s.owed[1:]
	}
	return nil
}
