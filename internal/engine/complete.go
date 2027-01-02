package engine

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"unicode"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/api/messages"
	"github.com/afrase/deshi/internal/attempt"
	"github.com/afrase/deshi/internal/connect"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// longestCompletion is how many tokens a completion may have, with what the model
// thinks. It is for a title or a line or two, and keeps a model that thinks on and on
// from costing much.
const longestCompletion = 1024

// Complete asks a model for one text, outside any chat.
func (h *Harness) Complete(ctx context.Context, connection, model, instructions, text string) (Answer, error) {
	return h.CompleteWithTitle(ctx, connection, model, instructions, text, "")
}

// CompleteWithTitle is Complete under another app title, unless that is blank.
func (h *Harness) CompleteWithTitle(ctx context.Context, connection, model, instructions, text, title string) (Answer, error) {
	switch {
	case strings.TrimSpace(instructions) == "":
		return Answer{}, errors.New("the instructions are empty")
	case strings.TrimSpace(text) == "":
		return Answer{}, errors.New("the text is empty")
	case strings.ContainsFunc(title, unicode.IsControl):
		// Found only with the other headers, it would look like a fault of the connection.
		return Answer{}, errors.New("the title has a line break or another control character in it")
	}
	ctx, done, err := h.checking(ctx)
	if err != nil {
		return Answer{}, err
	}
	defer done()
	var a Answer
	err = errFault // if it panics: this is the caller's goroutine
	h.protect("", func() {
		a, err = h.complete(ctx, Options{Connection: connection, Model: model}, instructions, text, strings.TrimSpace(title))
	})
	if err != nil && ctx.Err() != nil {
		err = context.Cause(ctx)
	}
	return a, public(err)
}

func (h *Harness) complete(ctx context.Context, o Options, instructions, text, title string) (Answer, error) {
	conn, l, err := h.selection(o)
	if err != nil {
		return Answer{}, err
	}
	models := frugal{h}
	q := inquiry{h: h, models: models, limited: true, title: title, conn: conn, plan: attempt.New(models.OptionsFor(conn, l, o, ""))}
	// Made here and not from records, so that nothing of a chat can get into it.
	chat := view.Request{System: instructions, Messages: []view.Message{{Parts: []view.Part{{Text: text}}}}}
	q.build = func(bool) (api.Request, int64, error) {
		request := requestWith(chat, q.conn, q.plan.Options)
		request.Typed = q.plan.Options.API != q.unlimited
		return request, view.TextTokens(len(instructions) + len(text)), nil
	}
	reply, err := q.send(ctx, false)
	if err != nil {
		return Answer{Usage: q.usage}, err
	}
	// Without a chat nothing else would remember it, and each completion would be
	// refused first.
	if q.plan.Changed() {
		if len(q.plan.RefusedBy) > 0 {
			h.keepMove(conn, q.plan)
		}
		// The limit is ours, so what came of it is none of the model.
		q.plan.Found.Asked, q.plan.Found.Output = 0, 0
		h.learn(conn, q.plan)
	}
	said := strings.TrimSpace(reply.Text)
	if why := noCompletion(reply, said); why != "" {
		return Answer{Usage: q.usage}, &Error{Kind: KindNoAnswer, Message: why}
	}
	return Answer{Text: said, Usage: q.usage}, nil
}

// noCompletion says why a reply is no whole answer, or "" if it is one.
func noCompletion(r log.Reply, said string) string {
	switch {
	case r.Stop == log.StopRefusal:
		return "the model refused to answer"
	case r.Stop == log.StopLength || r.Stop == log.StopWindow:
		return "the answer was cut off at the longest reply allowed"
	case len(r.Calls) > 0 || r.Half:
		return "the model asked for a tool and has none"
	case said == "":
		return "the model wrote no answer"
	default:
		return ""
	}
}

// namesLimit says whether a refusal speaks of the limit for a completion. Chat
// Completions has an older name for it, which the plan tries by itself.
func (q *inquiry) namesLimit(failure *log.Error) bool {
	name := "max_output_tokens"
	if API(q.plan.Options.API) == APIChat {
		name = "max_tokens"
	}
	return strings.Contains(strings.ToLower(failure.Param+" "+failure.Message), name)
}

// withoutLimit leaves that limit out after a refusal: not every server takes the field.
// Messages can't do without.
func (q *inquiry) withoutLimit(failure *log.Error) bool {
	over := q.plan.Options.API
	if !q.limited || q.unlimited == over || API(over) == APIMessages || api.Kind(failure.Kind) != api.Refused {
		return false
	}
	q.unlimited = over
	return true
}

// frugal picks the options for a request that is short and that no other follows.
type frugal struct{ *Harness }

// OptionsFor asks for as little thinking as the model is known to take. Nothing is
// cached, since writing it costs more and nobody would read it.
func (f frugal) OptionsFor(c Connection, l connect.Listing, o Options, over API) log.Options {
	m := f.known(c, l, o.Model, over)
	o.Effort = ""
	if m.EffortsFrom != FromOthers { // those are not of this model
		o.Effort = connect.LowestEffort(m.Efforts)
	}
	picked := f.pick(c, l, o, m)
	picked.Adaptive, picked.Unsure = false, false
	picked.AutoCache, picked.Cache = true, ""
	picked.Asked = min(longestCompletion, messages.MaxTokens(picked.Window, cmp.Or(picked.Asked, picked.Output)))
	return picked
}
