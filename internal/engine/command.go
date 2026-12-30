package engine

import (
	"cmp"
	"context"
	"errors"
	"path/filepath"
	"slices"
	"time"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/notes"
	"github.com/afrase/deshi/internal/shell"
	"github.com/afrase/deshi/internal/view"
)

// Command is a command that was left running, or whose processes were.
type Command struct {
	Call    string // its id in the chat
	Command string
	Output  string // the path of its output file
	PID     int
	Started time.Time // by the process table
}

// command is a command that was started and of which something may still run.
type command struct {
	*shell.Command

	call log.Call
	out  string // its output file, relative to the chat's folder

	ended   bool // its own end is in the log
	left    bool // it has ended, but not all that it started
	stopped bool // somebody asked for its end
}

// Running gives the commands that were left running, the oldest first.
func (s *Session) Running() []Command {
	s.live.mu.Lock()
	defer s.live.mu.Unlock()
	return slices.Clone(s.live.running)
}

// StopCommand stops the command and waits for its processes to exit.
func (s *Session) StopCommand(ctx context.Context, call string) error {
	var c *command
	err := s.ask(ctx, func() error {
		if s.turn != nil && s.turn.command != nil && s.turn.command.call.Call == call {
			c = s.turn.command
		}
		for _, other := range s.commands {
			if other.call.Call == call {
				c = other
			}
		}
		switch {
		case c != nil:
			return nil
		case s.turn != nil && s.turn.command == nil && len(s.turn.calls) > 0 && s.turn.calls[0].Call == call && s.turn.calls[0].Tool != "":
			return errors.New("a tool call is ended only by Stop")
		default:
			return s.free()
		}
	})
	if err != nil || c == nil {
		return err
	}
	stuck := make(chan []int, 1)
	s.work(func() { stuck <- s.stop(c) }, func(error) { stuck <- nil })
	select {
	case pids := <-stuck:
		return stuckError(pids)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// stop ends a command and returns when that is in the log, with the
// processes that could not be ended. It must not run in the session's own
// goroutine.
func (s *Session) stop(c *command) []int {
	s.do(func() { c.stopped = true })
	stuck := c.Stop()
	if len(stuck) == 0 {
		<-c.Gone()
	}
	s.do(func() {
		// The command in front has somebody who waits for it.
		if !slices.Contains(s.commands, c) {
			return
		}
		s.ended(c)
		if len(stuck) == 0 {
			s.gone(c)
		}
	})
	return stuck
}

// launch starts a command and waits for it, all in a goroutine of its own.
//
//nolint:contextcheck // a command outlives the call that began the turn
func (s *Session) launch(call log.Call) {
	t := s.turn
	ctx, cancel := context.WithCancel(context.Background())
	inFront, handOver := context.WithCancel(context.Background())
	t.busy, t.command, t.cancel, t.handOver = true, nil, cancel, handOver
	for _, m := range t.steers {
		s.hurry(m)
	}
	s.work(func() {
		defer cancel()
		defer handOver()
		out := filepath.Join("out", call.Call+".txt")
		env := append(slices.Clone(s.h.config.Env(s.id)), "DESHI_CHAT="+s.dir, "DESHI_CALL="+call.Call)
		if ctx.Err() != nil {
			s.report(t, s.calledOff)
			return
		}
		started, err := shell.Start(shell.Spec{
			Command: call.Command, Dir: s.first.Folder, Env: env,
			Output: filepath.Join(s.dir, out),
			Live:   func(p shell.Piece) { s.live.pass(Output{Call: call.Call, Offset: p.Offset, Data: p.Data}) },
		})
		if err != nil {
			s.report(t, func() { s.notStarted(call, err) })
			return
		}
		c := &command{Command: started, call: call, out: out}
		err = errNotBegun // unless started comes to its end
		s.report(t, func() { err = s.started(c) })
		if err != nil {
			c.Drop()
			s.report(t, func() {
				if t.end != nil {
					s.calledOff()
					return
				}
				s.notStarted(call, err)
			})
			return
		}
		wait := shell.DefaultWait
		if call.Wait > 0 {
			wait = time.Duration(call.Wait) * time.Second
		}
		r := c.Wait(inFront, wait)
		ending := false
		s.report(t, func() { ending = t.end != nil })
		if ending { // it is being stopped, so it doesn't go to the background
			<-c.Done()
			r = c.Wait(context.Background(), 0)
		}
		s.report(t, func() { r.Reason = cmp.Or(r.Reason, whyStopped(r, t.end)) })
		result := resultOf(c, r, filepath.Join(s.dir, out), share(t.plan.Options.Window))
		s.report(t, func() { s.ran(c, result) })
	}, func(err error) {
		if s.turn == t {
			s.broke(err)
		}
	})
}

const closed = "the program was closed"

// whyStopped says why a command was stopped if it was with its turn, and not
// by the user.
func whyStopped(r shell.Result, end *log.End) string {
	switch {
	case r.How != shell.Stopped || end == nil:
		return ""
	case end.How == log.EndInterrupted:
		return closed
	case end.How == log.EndFailed:
		return "the turn failed"
	}
	return ""
}

func resultOf(c *command, r shell.Result, path string, limit int) log.Result {
	var footer string
	var jobBytes int
	if r.How == shell.Running {
		footer = notes.Running(c.call.Call, c.out, c.PID, r.StopLine())
		jobBytes = len(footer)
	} else {
		footer = r.LastLine()
	}
	text, written := shell.Text(path, view.Shown(c.out), footer, limit)
	return log.Result{
		Call: c.call.Call, How: string(r.How), Exit: exitOf(r), Took: r.Took.Milliseconds(),
		Bytes: r.Bytes, Left: leaves(r), JobBytes: jobBytes, Text: text, Written: written,
		Clipped: r.Bytes > int64(min(limit, shell.MaxText)-len(footer)-1),
	}
}

func exitOf(r shell.Result) *int {
	if r.How != shell.Ended || r.Exit < 0 {
		return nil
	}
	return &r.Exit
}

// leaves says whether something of a command that is over still runs.
func leaves(r shell.Result) bool {
	return r.How != shell.Running && len(r.Groups)+len(r.Stuck) > 0
}

// calledOff is for a turn that was halted before its command began.
func (s *Session) calledOff() {
	s.turn.busy = false
	s.next()
}

// started logs a command and lets it begin, in this order: whatever happens
// between the two, no command runs that the log doesn't know. An error says
// that it has not begun, as when the turn was halted meanwhile.
func (s *Session) started(c *command) error {
	t := s.turn
	if t.end != nil {
		return errNotBegun
	}
	err := s.add(log.Command{Call: c.call.Call, Command: c.call.Command, PID: c.PID, Start: c.Started, Out: c.out})
	if err != nil {
		s.halt(log.EndFailed, notWritten(err))
		return err
	}
	if err := c.Begin(); err != nil {
		return err
	}
	t.command = c
	return nil
}

// notStarted takes in that the command in front could not be run.
func (s *Session) notStarted(call log.Call, err error) {
	s.ran(nil, log.Result{Call: call.Call, How: log.HowNotRun, Text: shell.NotStarted(err)})
}

// ran takes in the result of the command in front. c is nil if it did not
// start.
func (s *Session) ran(c *command, r log.Result) {
	t := s.turn
	t.busy, t.command = false, nil
	r.Asks = t.asks
	s.answer(r)
	running, behind := r.How == log.HowRunning, ""
	if running || r.Left {
		s.keep(c, !running)
	}
	// The model wrote its commands as a sequence, so they don't go on beside
	// one that isn't over. Nor may they before it has read what the user said.
	switch {
	case running:
		behind = shell.NotRunBehind
	case r.Asks:
		behind = notRunAsked
	}
	t.asks = false
	for behind != "" && t.end == nil && len(t.calls) > 0 {
		s.answer(log.Result{Call: t.calls[0].Call, How: log.HowNotRun, Text: behind})
	}
	s.next()
}

const (
	stoppedByFault = "[stopped by a fault in the program]"
	cutOffByFault  = "[cut off by a fault in the program. " + maybeDone + "]"
)

// broke is for a panic beside the call in front: nobody waits for it now.
func (s *Session) broke(err error) {
	t := s.turn
	t.end = &log.End{Turn: t.number, How: log.EndFailed, Error: logged(err)}
	r := log.Result{Call: t.calls[0].Call, How: log.HowNotRun, Text: notRun(log.EndFailed)}
	c := t.command
	switch {
	case c != nil:
		r.How, r.Left, r.Text = log.HowUnknown, true, stoppedByFault
	case openBooks(s.records).asked == r.Call:
		r.How, r.Text = log.HowUnknown, cutOffByFault
	}
	s.ran(c, r)
	if c != nil {
		s.work(func() { s.stop(c) }, func(error) {})
	}
}

// keep looks after a command in the background. over says that its own end
// is known, and only what it left behind still runs.
func (s *Session) keep(c *command, over bool) {
	c.ended, c.left = over, over
	s.commands = append(s.commands, c)
	s.showRunning()
	s.work(func() {
		select {
		case <-c.Done():
		case <-s.over:
			return
		}
		s.do(func() { s.ended(c) })
		select {
		case <-c.Gone():
		case <-s.over:
			return
		}
		s.do(func() { s.gone(c) })
	}, func(error) {})
}

// ended logs the end of a command in the background.
//
//nolint:contextcheck // it doesn't wait
func (s *Session) ended(c *command) {
	if c.ended {
		return
	}
	r := c.Wait(context.Background(), 0) // it is over, so this returns at once
	c.ended, c.left = true, leaves(r)
	if !c.left {
		s.remove(c)
	}
	s.logEnd(log.Ended{
		At: r.At.Truncate(time.Millisecond), Call: c.call.Call, How: string(r.How), Exit: exitOf(r),
		Took: r.Took.Milliseconds(), Left: c.left, Reason: r.Reason,
	})
}

// gone logs the end of what a command left behind.
func (s *Session) gone(c *command) {
	if !c.left {
		return
	}
	c.left = false
	s.remove(c)
	e := log.Ended{Call: c.call.Call, How: log.HowEnded, Took: time.Since(c.Started).Milliseconds(), Reason: c.LateReason()}
	if c.stopped || e.Reason != "" {
		e.How = log.HowStopped
	}
	s.logEnd(e)
}

func (s *Session) remove(c *command) {
	s.commands = slices.DeleteFunc(s.commands, func(other *command) bool { return other == c })
	s.showRunning()
}

func (s *Session) showRunning() {
	running := make([]Command, len(s.commands))
	for i, c := range s.commands {
		running[i] = Command{
			Call: c.call.Call, Command: c.call.Command, Output: filepath.Join(s.dir, c.out), PID: c.PID, Started: c.Started,
		}
	}
	s.live.set(func() { s.live.running = running })
	if s.lock == nil {
		return
	}
	first := ""
	if len(running) > 0 {
		first = notes.Brief(running[0].Command)
	}
	if err := s.lock.Tell(first); err != nil {
		s.h.config.Log.Warn("a chat's lock could not be written", "chat", s.id, "error", err)
	}
}

// logEnd writes the end of a command, which may come at any time. In a quiet
// chat it may start a turn.
func (s *Session) logEnd(e log.Ended) {
	if s.closing && e.How == log.HowStopped && e.Reason == "" {
		e.Reason = closed
	}
	if t := s.turn; t != nil {
		if err := s.settle(e); err != nil {
			s.halt(log.EndFailed, notWritten(err))
			return
		}
		// The summary will tell it, so it isn't due any more after the turn.
		if t.summary != nil && t.summary.by == log.CompactByUser {
			t.wakes = t.wakes || notes.Due(s.records, false).Wakes
		}
		return
	}
	s.owed = append(s.owed, e) // load writes it
	if err := s.load(); err != nil {
		s.h.config.Log.Warn("the end of a command could not be written", "chat", s.id, "call", e.Call, "error", err)
		return
	}
	defer s.unload()
	s.wake(false)
}
