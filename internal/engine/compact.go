package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/afrase/deshi/internal/attempt"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/notes"
	"github.com/afrase/deshi/internal/prompts"
	"github.com/afrase/deshi/internal/view"
)

const (
	// causeCompact is the cause of a turn that only makes the chat shorter.
	causeCompact = "compact"

	// What the harness may do by itself in one turn.
	maxCompactions = 2
	maxHalvings    = 2
)

// summary is what the model is asked for instead of the next step.
type summary struct {
	by      string // log.CompactByUser or log.CompactByHarness
	hint    string
	noCalls bool // it gave no usable summary before, so now it may not run a command
}

// Only the last compaction on the active path is visible. A plain one
// lists user messages instead of giving the model a summary to update.
func (s *summary) note(records []log.Record) string {
	var update string
	for _, r := range slices.Backward(view.Path(records)) {
		if c, ok := r.Body.(log.Compact); ok {
			if c.How == log.CompactModel {
				update = prompts.CompactUpdate()
			}
			break
		}
	}
	return view.Tag("compact", nil, notes.Joined("\n\n", prompts.Compact(), update, s.hint))
}

// Compact starts a turn for a summary. A plain summary needs no model.
func (s *Session) Compact(ctx context.Context, hint string, plain bool) error {
	return s.speak(ctx, "", func(*notes.NamedSkill) error {
		if s.turn != nil {
			return ErrRunning
		}
		if err := s.load(); err != nil {
			return err
		}
		defer s.unload()
		return s.compactNow(hint, plain)
	})
}

// compactNow starts the turn. The log has to be loaded.
func (s *Session) compactNow(hint string, plain bool) error {
	if _, given := givenFiles(s.records); !given {
		return errors.New("nothing has been said in the chat yet")
	}
	var conn Connection
	_, options, _ := view.Picked(s.records)
	if !plain {
		var err error
		if conn, options, err = s.model(); err != nil {
			return err
		}
	}
	if err := s.begin(log.Turn{Cause: causeCompact, Hint: hint}, conn, options); err != nil {
		return err
	}
	s.turn.summary = &summary{by: log.CompactByUser, hint: hint}
	if plain {
		s.compacted(log.CompactPlain, log.Reply{})
	} else {
		s.send()
	}
	return nil
}

// cutShort gives the hint of the last turn if it was to make the chat shorter
// and didn't.
func cutShort(records []log.Record) (hint string, ok bool) {
	for _, r := range slices.Backward(view.Path(records)) {
		switch b := r.Body.(type) {
		case log.Compact:
			return "", false
		case log.Turn:
			return b.Hint, b.Cause == causeCompact
		default:
		}
	}
	return "", false
}

// isFull says whether so much was said that the model has too little room
// left: 15 percent of its window or 16,000 tokens, if that is more, but never
// more than a quarter. Of a window that isn't known nobody can say it.
func isFull(tokens, window int64) bool {
	return window > 0 && tokens > view.CompactAt(window)
}

// mayCompact says whether the harness may make the chat shorter by itself,
// and whether that would help. If nothing was said since the last time, only
// a plain one can still make it shorter.
func (s *Session) mayCompact(records []log.Record, plain bool) bool {
	t := s.turn
	if t.compactions == maxCompactions {
		return false
	}
	last, bare := lastCompact(records)
	return !bare || plain && (len(last.Images) > 0 || filled(last) > room(records, t.plan.Options.Window))
}

// lastCompact gives the last compaction if nothing was said after it.
func lastCompact(records []log.Record) (log.Compact, bool) {
	for _, r := range slices.Backward(view.Path(records)) {
		switch b := r.Body.(type) {
		case log.Compact:
			return b, true
		case log.Input:
			// The lists of servers and skills come after each compaction, and nobody
			// has said anything with them.
			if strings.TrimSpace(b.Text) != "" || b.Skill != nil || len(b.Images)+len(withoutLists(b)) > 0 {
				return log.Compact{}, false
			}
		case log.Reply, log.Result:
			return log.Compact{}, false
		default:
		}
	}
	return log.Compact{}, false
}

// remedy gives what to do after a refusal. Before anything is lost, try
// halving the old images and outputs. Only a known size problem justifies
// a plain compaction without asking the user.
func (s *Session) remedy(failure *log.Error) func() {
	t := s.turn
	size := t.plan.Before(t.bytes)
	r := attempt.Request{Conn: t.conn, Records: s.records, Half: t.trial, Bytes: size, Tokens: t.tokens}
	retry, failure := t.plan.Retry(s.h, r, failure)
	if retry {
		return s.send
	}
	if failure == nil {
		return nil
	}
	t.full = t.full || ErrorKind(failure.Kind) == KindTooBig
	tried := t.trial != nil
	t.trial = nil // refused, so nothing has changed
	if !tried && t.halvings < maxHalvings {
		if drop, ok := t.plan.Halve(s.records, failure); ok {
			t.halvings++
			t.trial = &log.Shrink{Why: attempt.Why(failure), Drop: drop, Before: size}
			return s.send
		}
	}
	if !t.full || t.summary == nil && !s.mayCompact(view.With(s.records, log.Void{Error: *failure}), true) {
		return nil
	}
	if t.summary == nil { // else it was counted when the model was asked
		t.compactions++
	}
	return func() { s.compacted(log.CompactPlain, log.Reply{}) }
}

// summed takes in the reply to the request for a summary. A partial summary
// cannot replace the conversation, even if it has some text.
func (s *Session) summed(reply log.Reply) {
	t := s.turn
	message := "the model was asked for a summary and wrote none"
	switch {
	case reply.Stop == log.StopLength || reply.Stop == log.StopWindow:
		message = "the model stopped before finishing the summary: " + reply.Stop
	case strings.TrimSpace(reply.Text) != "" && reply.Stop != log.StopRefusal:
		if err := s.keepTrial(); err != nil {
			s.halt(log.EndFailed, notWritten(err))
			return
		}
		s.compacted(log.CompactModel, reply)
		return
	}
	again := !t.summary.noCalls && t.end == nil
	void := log.Void{
		Request: reply.Request, Usage: reply.Usage,
		Error: log.Error{Kind: string(KindNoSummary), Message: message},
	}
	if again {
		void.Again = time.Now().UTC().Truncate(time.Millisecond)
	}
	if err := s.add(void); err != nil {
		s.halt(log.EndFailed, notWritten(err))
		return
	}
	switch {
	case t.end != nil:
		s.finish()
	case again:
		t.summary.noCalls = true
		s.send()
	default:
		s.compacted(log.CompactPlain, log.Reply{})
	}
}

// keepTrial logs what the last request left out, if it did, now that the
// server took it.
func (s *Session) keepTrial() error {
	t := s.turn
	options, was, changed := t.plan.Options, t.plan, t.plan.Changed()
	shrinks, halved := t.plan.LeftOut(t.trial), t.trial != nil
	t.trial, t.plan = nil, attempt.New(options)
	if changed {
		// Before the record, as who reads that may ask at once what the model
		// takes now.
		if len(was.RefusedBy) > 0 {
			s.h.keepMove(t.conn, was)
		}
		if !halved { // else that may be why the server took it
			s.h.learn(t.conn, was)
		}
		if err := s.add(options); err != nil {
			return err
		}
	}
	for _, body := range shrinks {
		if shrink, ok := body.(log.Shrink); ok {
			shrink.After = t.bytes
			if err := s.add(shrink); err != nil {
				return err
			}
		}
	}
	return nil
}

// compacted writes the message that the model goes on from, and goes on. how
// is log.CompactModel, with the reply that has the summary, or
// log.CompactPlain.
func (s *Session) compacted(how string, reply log.Reply) {
	t := s.turn
	c := s.anew(how, strings.TrimSpace(reply.Text))
	c.By, c.How, c.Request, c.Usage = log.CompactByHarness, how, reply.Request, reply.Usage
	if t.summary != nil {
		c.By = t.summary.by
	}
	c.Before = view.Tokens(s.records)
	c.After = view.Tokens(view.With(s.records, c))
	if err := s.add(c); err != nil {
		s.halt(log.EndFailed, notWritten(err))
		return
	}
	t.plan.Compacted()
	t.summary, t.trial, t.full = nil, nil, false
	if c.By == log.CompactByUser || t.end != nil {
		s.halt(log.EndDone, nil)
		return
	}
	s.send()
}
