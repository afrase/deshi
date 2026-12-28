package deshi

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

const (
	// causeCompact is the cause of a turn that only makes the chat shorter.
	causeCompact = "compact"

	// What the harness may do by itself in one turn.
	maxCompactions = 2
	maxHalvings    = 2
)

const compactText = "This chat is about to be cut down. Write the summary you will go on from. Do not run a command or call a tool. " +
	"Say: what the user wants, in their own words where it matters; what was decided and why; what is done; what is not; " +
	"which files and commands matter; if you follow a skill, its file and the step you are at; what you were doing just now."

// summary is what the model is asked for instead of the next step.
type summary struct {
	by      string // log.CompactByUser or log.CompactByHarness
	hint    string
	noCalls bool // it wrote none when it was asked before, so now it may not run a command
}

// Compact makes the chat shorter: from then on the model gets one message
// with a summary instead of all that was said. It is a turn of its own, with
// the cause "compact", and returns when that has begun. Nothing is deleted.
//
// The model writes the summary, and hint says what it should keep. With plain
// it isn't asked: a list of the user's messages stands for the summary then.
// That sends nothing and needs neither a model nor a connection, so it is the
// way out of a chat that a server refuses for whatever reason.
//
// The errors are those of Send.
func (s *Session) Compact(ctx context.Context, hint string, plain bool) error {
	return s.speak(ctx, "", func(*namedSkill) error {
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
	options, _ := lastOptions(s.records)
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
	return window > 0 && tokens > compactAt(window)
}

func compactAt(window int64) int64 {
	return window - min(max(window*15/100, 16_000), window/4)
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
	return !bare || plain && (len(last.Images) > 0 || filled(last) > room(records, t.options.Window))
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

// remedy gives what may help after the server refused a request for what is in
// it, or nil. Reasoning that it can't use goes first, and if it doesn't take the
// model over this API, the next one is tried. A reply that may not be as long as
// was asked for is asked for shorter. Then new pictures are left out, and
// fields that nobody said the model takes, also from a request that is a trial
// already. Before anything is lost it then tries half of the images and outputs,
// or none of the old images if the server names those. If it is clear that the
// size was the reason, the chat is then made shorter without the model. If not,
// as with a 400 that may be about money, the chat stays as it is and the user
// decides.
//
// It sets the kind of the failure if more is known than the server said.
func (s *Session) remedy(failure *log.Error) func() {
	t := s.turn
	size := t.bytes
	if t.unsure { // the pictures may come back
		size = t.unseen.Before
	}
	if t.withoutReasoning(s.records, t.trial, failure, size) || s.h.move(t.conn, &t.attempt, failure) {
		return s.send
	}
	if failure = t.toMend(failure); failure == nil {
		return nil
	}
	if t.shorter(t.conn, failure) || t.leaveOut(s.records, t.trial, failure, size, t.tokens) {
		return s.send
	}
	if !isRefused(failure) {
		return nil
	}
	t.full = t.full || ErrorKind(failure.Kind) == KindTooBig
	tried := t.trial != nil
	t.trial = nil // refused, so nothing has changed
	if !tried && t.halvings < maxHalvings {
		if drop, ok := t.halve(s.records, failure); ok {
			t.halvings++
			t.trial = &log.Shrink{Why: why(failure), Drop: drop, Before: size}
			return s.send
		}
	}
	if !t.full || t.summary == nil && !s.mayCompact(with(s.records, log.Void{Error: *failure}), true) {
		return nil
	}
	if t.summary == nil { // else it was counted when the model was asked
		t.compactions++
	}
	return func() { s.compacted(log.CompactPlain, log.Reply{}) }
}

// isRefused says whether the server refused what is in a request, so that a
// smaller one may do.
func isRefused(failure *log.Error) bool {
	return ErrorKind(failure.Kind) == KindTooBig || ErrorKind(failure.Kind) == KindRefused
}

// summed takes in the reply to the request for a summary. Any text in it is
// one, but for the words of a model that refused.
func (s *Session) summed(reply log.Reply) {
	t := s.turn
	if strings.TrimSpace(reply.Text) != "" && reply.Stop != log.StopRefusal {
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
		Error: log.Error{Kind: string(KindNoSummary), Message: "the model was asked for a summary and wrote none"},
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
	options, was, changed := t.options, t.attempt, t.changed()
	shrinks, halved := t.leftOut(t.trial), t.trial != nil
	t.trial, t.attempt = nil, newAttempt(options)
	if changed {
		// Before the record, as who reads that may ask at once what the model
		// takes now.
		if len(was.refusedBy) > 0 {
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
	c.After = view.Tokens(with(s.records, c))
	if err := s.add(c); err != nil {
		s.halt(log.EndFailed, notWritten(err))
		return
	}
	t.compacted()
	t.summary, t.trial, t.full = nil, nil, false
	if c.By == log.CompactByUser || t.end != nil {
		s.halt(log.EndDone, nil)
		return
	}
	s.send()
}

// why gives the reason of a shrink in the server's shortest words.
func why(failure *log.Error) string {
	if failure.Status != 0 {
		return strconv.Itoa(failure.Status)
	}
	return failure.Kind
}
