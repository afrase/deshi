package deshi

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// Answer is what the model said to a question.
type Answer struct {
	Text  string
	Usage Usage // of all requests it took
}

// Ask puts one question on top of the chat and gives the answer. The chat
// doesn't change: nothing is written, no command is run and no event comes of
// it. While a turn runs, here or in another program, the question is about all
// before that turn.
//
// A busy server is asked again as in a turn. If it refuses the request, that is
// tried once more without half of the old images and outputs. An error of the
// server is an *Error, and beside it the Answer has the usage so far.
func (s *Session) Ask(ctx context.Context, text string) (Answer, error) {
	if strings.TrimSpace(text) == "" {
		return Answer{}, errors.New("the question is empty")
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go func() {
		select {
		case <-s.over:
			cancel(ErrClosed)
		case <-ctx.Done():
		}
	}()
	var a Answer
	err := errFault // if it panics: this is the caller's goroutine
	s.protect(func() { a, err = s.question(ctx, text) })
	if err != nil && ctx.Err() != nil {
		err = context.Cause(ctx)
	}
	return a, public(err)
}

// inquiry is what is asked, and of whom.
type inquiry struct {
	s       *Session
	adapter api.Adapter
	options log.Options
	records []log.Record // the chat that it is about
	more    []log.Body   // what is sent beside it
	usage   Usage
}

// question asks at most twice. The words before a command are no answer yet, so
// a model that wants to run one is asked again and may not.
func (s *Session) question(ctx context.Context, text string) (Answer, error) {
	records, err := s.recorded(ctx)
	if err != nil {
		return Answer{}, err
	}
	records = finished(records)
	conn, options, moved, err := s.h.modelOf(records)
	if err != nil {
		return Answer{}, err
	}
	if moved {
		records = with(records, options)
	}
	adapter, err := s.h.adapter(ctx, conn, s.h.config.Env(s.id))
	if err != nil {
		return Answer{}, err
	}
	q := inquiry{s: s, adapter: adapter, options: options, records: records, more: []log.Body{log.Input{Text: text}}}
	for _, noCalls := range []bool{false, true} {
		reply, err := q.send(ctx, noCalls)
		if err != nil {
			return Answer{Usage: q.usage}, err
		}
		if reply.Stop == log.StopRefusal {
			return Answer{Usage: q.usage}, &Error{Kind: KindNoAnswer, Message: "the model refused to answer"}
		}
		said := strings.TrimSpace(reply.Text)
		if said != "" && (noCalls || len(reply.Calls) == 0 && !reply.Half) {
			return Answer{Text: said, Usage: q.usage}, nil
		}
	}
	return Answer{Usage: q.usage}, &Error{Kind: KindNoAnswer, Message: "the model was asked twice and wrote no answer"}
}

// send gives the reply to one request. Lost tries and a refusal for size are
// made good as in a turn, but nothing is written down.
func (q *inquiry) send(ctx context.Context, noCalls bool) (log.Reply, error) {
	var tries api.Retry
	for {
		request, tokens, err := q.s.request(q.records, q.options, noCalls, q.more...)
		if err != nil {
			return log.Reply{}, err
		}
		body, err := q.adapter.Build(request)
		if err != nil {
			return log.Reply{}, err
		}
		began := time.Now()
		reply, err := q.adapter.Stream(ctx, body, func(api.Delta) {})
		q.usage.add(reply.Usage)
		if err == nil {
			return reply, nil
		}
		failure := logged(err)
		if refused(failure, tokens, q.options.Window) && q.halve() {
			tries = api.Retry{}
			continue
		}
		wait, again := tries.Next(err, q.s.h.clock.slept(began))
		if !again {
			return log.Reply{}, errorOf(failure)
		}
		if err := q.s.h.clock.wait(ctx, wait); err != nil {
			return log.Reply{}, err
		}
	}
}

// halve makes the request smaller, once.
func (q *inquiry) halve() bool {
	if len(q.more) > 1 {
		return false
	}
	drop, ok := view.Halve(q.records)
	if ok {
		q.more = []log.Body{log.Shrink{Drop: drop}, q.more[0]}
	}
	return ok
}

func (u *Usage) add(more *log.Usage) {
	if more == nil {
		return
	}
	u.Input += more.Input
	u.CacheRead += more.CacheRead
	u.CacheWrite += more.CacheWrite
	u.Output += more.Output
	u.Thinking += more.Thinking
	u.Cost += more.Cost
}
