package deshi

import (
	"context"
	"slices"
	"time"

	"github.com/afrase/deshi/internal/log"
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

// Steer puts a message into the turn that runs. It returns when the message
// is in the log (true) or the turn has ended without it (false): then Send
// it. It may name a skill as in Send. With an error the chat doesn't have the message either, also when ctx
// was done first.
//
// The model gets it with the next request: after the commands of its last
// reply, before the next try of a failed one, or in one more request if the
// model was just done. No command is ended for it, but one that runs for ten
// more seconds goes on in the background. A call to a tool server is waited for,
// and one that asks the user something is taken back at once. A message with a
// Cause isn't the user's: it waits until they have answered. A turn that only
// makes the chat shorter takes no message.
func (s *Session) Steer(ctx context.Context, p Prompt) (taken bool, err error) {
	var m *steer
	err = s.speak(ctx, p.Slash, func(named *namedSkill) error {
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
	n := s.news(false, share(t.options.Window))
	put := func(in log.Input) bool {
		in.Notes, in.Told = slices.Concat(n.notes, in.Notes), n.told
		n = news{}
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
	return n.told == nil || n.canWait() || put(log.Input{Steered: true})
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
