package engine

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/attempt"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/report"
	"github.com/afrase/deshi/internal/view"
)

// Answer is what the model said to a question.
type Answer struct {
	Text  string
	Usage Usage // of all requests it took
}

// Ask runs a read-only inquiry against the last finished turn.
func (s *Session) Ask(ctx context.Context, text string) (Answer, error) {
	if strings.TrimSpace(text) == "" {
		return Answer{}, errors.New("the question is empty")
	}
	ctx, cancel := s.whileOpen(ctx)
	defer cancel()
	var a Answer
	err := errFault // if it panics: this is the caller's goroutine
	s.protect(func() { a, err = s.question(ctx, text) })
	if err != nil && ctx.Err() != nil {
		err = context.Cause(ctx)
	}
	return a, public(err)
}

// whileOpen gives a context that is done, with ErrClosed as its cause, when the
// chat is closed. The function ends it, and has to be called.
func (s *Session) whileOpen(ctx context.Context) (context.Context, func()) {
	open, end := context.WithCancelCause(ctx)
	go func() {
		select {
		case <-s.over:
			end(ErrClosed)
		case <-open.Done():
		}
	}()
	return open, func() { end(nil) }
}

// inquiry is what is asked outside the log of any chat, and of whom.
type inquiry struct {
	h       *Harness
	models  attempt.Models // which picks the options for another API
	session string         // the chat that asks; "" for none
	title   string         // what the app is called in X-Title; "" for the usual name
	conn    Connection
	plan    attempt.State
	// build makes the request as the plan has it now, and estimates its size in tokens.
	build func(noCalls bool) (api.Request, int64, error)

	records []log.Record // the chat that it is about; nil for none
	half    *log.Shrink  // what is left out of the chat to make it smaller; nil: nothing
	usage   Usage

	limited   bool   // the reply has a limit of ours, as that of a completion
	unlimited string // the API over which the server doesn't take that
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
		records = view.With(records, options)
	}
	q := inquiry{h: s.h, models: s.h, session: s.id, conn: conn, plan: attempt.New(options), records: records}
	q.build = func(noCalls bool) (api.Request, int64, error) {
		return s.request(q.records, q.conn, q.plan.Options, noCalls, append(q.plan.LeftOut(q.half), log.Input{Text: text})...)
	}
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

// send gives the reply to one request. Lost tries and a refusal are made good
// as in a turn, but nothing is written down.
func (q *inquiry) send(ctx context.Context, noCalls bool) (log.Reply, error) {
	var tries api.Retry
	for {
		request, tokens, err := q.build(noCalls)
		if err != nil {
			return log.Reply{}, err
		}
		adapter, err := q.h.adapter(ctx, q.conn, q.plan.Options.API, q.session, q.title)
		if err != nil {
			return log.Reply{}, err
		}
		body, err := adapter.Build(request)
		if err != nil {
			return log.Reply{}, err
		}
		began := time.Now()
		reply, err := adapter.Stream(ctx, body, func(api.Delta) {})
		q.h.price(reply.Usage, q.conn, q.plan.Options)
		report.AddUsage(&q.usage, reply.Usage)
		if err == nil {
			q.plan.Accepted()
			return reply, nil
		}
		failure := logged(err)
		q.plan.Answered(reply)
		if q.remedy(failure, tokens) {
			tries = api.Retry{}
			continue
		}
		wait, again := tries.Next(err, q.h.clock.slept(began))
		if !again {
			if q.plan.AfterRetries(q.records, q.half, failure, 0) {
				continue
			}
			return log.Reply{}, errorOf(q.plan.Unanswered(q.conn, failure))
		}
		if err := q.h.clock.wait(ctx, wait); err != nil {
			return log.Reply{}, err
		}
	}
}

// remedy is that of a turn, but it halves the chat only once and never makes
// it anew.
func (q *inquiry) remedy(failure *log.Error, tokens int64) bool {
	r := attempt.Request{Conn: q.conn, Records: q.records, Half: q.half, Tokens: tokens}
	if q.namesLimit(failure) && q.withoutLimit(failure) {
		return true
	}
	retry, refusal := q.plan.Retry(q.models, r, failure)
	if !retry && q.withoutLimit(failure) {
		return true
	}
	if retry || refusal == nil || q.half != nil {
		return retry
	}
	drop, ok := q.plan.Halve(q.records, refusal)
	if ok {
		q.half = &log.Shrink{Drop: drop}
	}
	return ok
}
