package deshi

import (
	"context"

	"github.com/afrase/deshi/internal/log"
)

// Stop ends the turn that runs, and returns when its end is in the log and
// its command is gone, with all that this one started. What was left running
// before goes on, and nothing starts by itself until the next message. In a
// quiet chat Stop does nothing.
//
// A call to a tool server ends at once, whatever the server does with it. The
// command is asked to end and killed two seconds later. An error names
// the processes that live on even then: Running has them, and StopCommand
// may try again. If ctx is done first, the turn ends all the same.
//
// While another program works in the chat, the error is a *BusyError.
func (s *Session) Stop(ctx context.Context) error {
	var t *turn
	err := s.ask(ctx, func() error {
		if t = s.turn; t == nil {
			return s.free()
		}
		s.halt(log.EndStopped, nil)
		return nil
	})
	if err != nil || t == nil {
		return err
	}
	select {
	case <-t.over:
	case <-ctx.Done():
		return ctx.Err()
	}
	if t.killed != nil {
		select {
		case <-t.killed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if t.unwritten != nil {
		return errorOf(t.unwritten)
	}
	return stuckError(t.stuck)
}

// kill ends the command in front. It doesn't wait: the command reports as
// if it had ended by itself.
func (s *Session) kill() {
	t := s.turn
	if t.killed != nil {
		return
	}
	c, killed := t.command, make(chan struct{})
	t.killed = killed
	s.work(func() {
		defer close(killed)
		t.stuck = c.Stop()
	}, func(error) {})
}
