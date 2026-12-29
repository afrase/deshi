package engine

import (
	"context"
	"slices"
	"time"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/notes"
	"github.com/afrase/deshi/internal/view"
)

// steerWait is how much longer a command may hold up a message. Then it goes
// on in the background.
const steerWait = 10 * time.Second

// steer is a message that waits for the next step of the turn.
type steer struct {
	in    log.Input
	user  bool      // it is the user's, so it answers a question to them
	wait  timer     // until the command goes to the background
	taken chan bool // gets one answer
}

// Steer queues a message and waits to learn whether the turn took it.
func (s *Session) Steer(ctx context.Context, p Prompt) (taken bool, err error) {
	var m *steer
	err = s.speak(ctx, p.Slash, func(named *notes.NamedSkill) error {
		if s.turn == nil {
			return nil
		}
		in, err := s.input(p, named)
		if err != nil {
			return err
		}
		in.Steered = true
		m = &steer{in: in, user: p.Cause == "", taken: make(chan bool, 1)}
		s.turn.steers = append(s.turn.steers, m)
		if s.turn.busy {
			s.hurry(m)
		} else {
			s.take()
		}
		return nil
	})
	if err != nil || m == nil {
		return false, err
	}
	select {
	case taken = <-m.taken:
		return taken, nil
	case <-ctx.Done():
	}
	s.do(func() {
		m.stopWait()
		if t := s.turn; t != nil {
			t.steers = slices.DeleteFunc(t.steers, func(other *steer) bool { return other == m })
		}
	})
	// It may have been taken just before.
	select {
	case taken = <-m.taken:
		if taken {
			return true, nil
		}
	default:
	}
	return false, ctx.Err()
}

// take writes the messages that wait into the log, and what else the model
// has to be told now. It says no if the turn has ended over it. No call may
// be without its result.
//
// While the model is asked for a summary the messages go on waiting: they
// belong after it.
func (s *Session) take() bool {
	t := s.turn
	if t.summary != nil {
		return true
	}
	n := s.news(false, share(t.plan.Options.Window))
	put := func(in log.Input) bool {
		in.Notes, in.Told = slices.Concat(n.Notes, in.Notes), n.Told
		n = notes.News{}
		if err := s.add(in); err != nil {
			s.halt(log.EndFailed, notWritten(err))
			return false
		}
		return true
	}
	for len(t.steers) > 0 {
		m := t.steers[0]
		if !put(m.in) {
			return false
		}
		t.steers = t.steers[1:]
		m.stopWait()
		m.taken <- true
	}
	return n.Told == nil || n.CanWait() || put(log.Input{Steered: true})
}

func (m *steer) stopWait() {
	if m.wait != nil {
		m.wait.Stop()
		m.wait = nil
	}
}

// hurry gives the command in front a last few seconds, unless m is taken
// back meanwhile. A question to the user has none: a message of theirs is the
// answer, and any other waits for it.
func (s *Session) hurry(m *steer) {
	m.stopWait()
	t := s.turn
	if t.asks {
		if m.user {
			t.handOver()
		}
		return
	}
	if len(t.calls) == 0 {
		return
	}
	call := t.calls[0].Call
	m.wait = s.h.clock.after(steerWait, func() {
		s.report(t, func() {
			if slices.Contains(t.steers, m) && len(t.calls) > 0 && t.calls[0].Call == call && (m.user || !t.asks) {
				t.handOver()
			}
		})
	})
}

// Stop waits for the turn to end and its foreground command to exit.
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

// causeEnded is the cause of a turn that the harness starts itself.
const causeEnded = "command ended"

// maxOwnTurns is how many of those may follow each other without the user, so
// that a server that crashes again and again can't spend money all night.
const maxOwnTurns = 20

// mayWake says whether the harness may start a turn: the last one ended as
// done, nothing was rewound since, and it didn't start too many in a row.
//
// A turn that only made the chat shorter doesn't count: after a Stop the chat
// is as quiet as before.
func mayWake(records []log.Record) bool {
	done, own := false, 0
	compacting := false
	for _, r := range view.Path(records) {
		switch b := r.Body.(type) {
		case log.Turn:
			compacting = b.Cause == causeCompact
			done = done && compacting
			switch b.Cause {
			case "":
				own = 0
			case causeEnded:
				own++
			}
		case log.Input:
			if b.Steered && b.Text != "" {
				own = 0
			}
		case log.Rewind:
			done = false
		case log.End:
			done = b.How == log.EndDone && (done || !compacting)
		default:
		}
	}
	return done && own < maxOwnTurns
}
