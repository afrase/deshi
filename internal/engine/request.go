package engine

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/attempt"
	"github.com/afrase/deshi/internal/connect"
	"github.com/afrase/deshi/internal/instructions"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// model gives the connection and the options for a new turn. What was known
// of the model when it was picked stands, unless the connection has another
// address since, or somebody names another API and no reply came yet. A size of
// which nobody knew anything then is taken in.
func (s *Session) model() (Connection, log.Options, error) {
	conn, options, moved, err := s.h.modelOf(s.records)
	if moved {
		err = s.add(options)
	}
	return conn, options, err
}

// modelOf is model for any log. moved says that the options are not in it.
func (h *Harness) modelOf(records []log.Record) (conn Connection, options log.Options, moved bool, err error) {
	_, picked, _ := view.Picked(records)
	conn, now, err := h.resolve(pickOf(records), records)
	switch {
	case err != nil:
		return conn, picked, false, err
	case now.API != picked.API || now.URL != picked.URL:
		return conn, now, true, nil
	case picked.Window == 0 && now.Window > 0:
		picked = attempt.Untold(picked)
		picked.Window, picked.Output = now.Window, cmp.Or(picked.Output, now.Output)
		return conn, picked, true, nil
	default:
		return conn, picked, false, nil
	}
}

// givenFiles gives the instruction files that the model has, and whether it has
// had any message at all. The first one brings them, and so does a compaction.
func givenFiles(records []log.Record) (files []log.File, given bool) {
	for _, r := range view.Path(records) {
		switch b := r.Body.(type) {
		case log.Input:
			if len(b.Files) > 0 {
				files = b.Files
			}
			given = true
		case log.Compact:
			files, given = b.Files, true
		default:
		}
	}
	return files, given
}

func sameTexts(a, b []log.File) bool {
	return slices.EqualFunc(a, b, func(a, b log.File) bool { return a.Text == b.Text })
}

func (s *Session) instructions(limit int) []log.File {
	if allow := s.h.config.ProjectInstructions; allow != nil && !allow(s.first.Folder) {
		return nil
	}
	found, err := instructions.Read(s.first.Folder, limit)
	if err != nil {
		s.h.config.Log.Warn("not all instruction files were read", "chat", s.id, "error", err)
	}
	files := make([]log.File, len(found))
	for i, f := range found {
		files[i] = log.File(f)
	}
	return files
}

// send asks the model to go on with the chat as it is in the log, or for a
// summary if the chat is about to become too long.
//
//nolint:contextcheck // a request outlives the call that began the turn
func (s *Session) send() {
	t := s.turn
	if !s.take() {
		return
	}
	if t.summary == nil && t.trial == nil {
		window := t.plan.Options.Window
		tokens := view.Tokens(s.records)
		if t.full || isFull(tokens, window) {
			if s.mayCompact(s.records, false) {
				t.compactions++
				t.summary = &summary{by: log.CompactByHarness}
			}
		} else if err := s.tellContext(tokens, window); err != nil {
			s.halt(log.EndFailed, notWritten(err))
			return
		}
	}
	why, noCalls := log.ForTurn, false
	more := t.plan.LeftOut(t.trial)
	if t.summary != nil {
		why, noCalls = log.ForCompact, t.summary.noCalls
		more = append(more, log.Input{Notes: []string{t.summary.note(s.records)}})
	}
	request, tokens, err := s.request(s.records, t.conn, t.plan.Options, noCalls, more...)
	if err != nil {
		s.halt(log.EndFailed, logged(err))
		return
	}
	t.tokens = tokens

	ctx, cancel := context.WithCancel(context.Background())
	t.busy, t.request, t.cancel = true, 0, cancel
	over := t.plan.Options.API
	s.work(func() {
		defer cancel()
		reply, err := s.exchange(ctx, t, over, request, why)
		s.report(t, func() { s.replied(reply, err) })
	}, func(err error) {
		if s.turn == t {
			s.replied(log.Reply{}, err)
		}
	})
}

// request makes the next request of a chat, as if more were in its log too,
// and estimates its size in tokens.
func (s *Session) request(records []log.Record, c Connection, o log.Options, noCalls bool, more ...log.Body) (api.Request, int64, error) {
	records = view.With(records, more...)
	chat, err := view.Build(records)
	if err != nil {
		return api.Request{}, 0, fmt.Errorf("the chat makes no request: %w", err)
	}
	request := requestWith(chat, c, o)
	request.NoCalls = noCalls
	request.Image = func(i log.Image) ([]byte, error) { return os.ReadFile(filepath.Join(s.dir, i.File)) }
	return request, view.Tokens(records), nil
}

// requestWith asks a model to go on with what it is sent, with these options.
func requestWith(chat view.Request, c Connection, o log.Options) api.Request {
	return api.Request{
		Chat: chat, Model: o.Model, Effort: o.Effort, Adaptive: o.Adaptive, Without: o.Without, AutoCache: o.AutoCache, Cache: connect.Cache(o.Cache),
		Window: o.Window, Output: cmp.Or(o.Asked, o.Output), Typed: c.Limits[o.Model].Output > 0,
	}
}

// exchange builds a request, logs it, sends it and reads the reply. It has a
// goroutine of its own, since the key store, the server and the host's
// environment may all take their time.
func (s *Session) exchange(ctx context.Context, t *turn, over string, request api.Request, why string) (log.Reply, error) {
	adapter, err := s.h.adapter(ctx, t.conn, over, s.id, "")
	if err != nil {
		return log.Reply{}, err
	}
	body, err := adapter.Build(request)
	if err != nil {
		return log.Reply{}, err
	}
	var n int64
	s.do(func() {
		if err = ctx.Err(); err != nil {
			return
		}
		if err = s.add(log.Request{Bytes: int64(len(body)), For: why}); err != nil {
			s.halt(log.EndFailed, notWritten(err))
			return
		}
		n = s.records[len(s.records)-1].N
		t.request, t.bytes, t.began = n, int64(len(body)), time.Now()
	})
	if err != nil {
		return log.Reply{}, err
	}
	return adapter.Stream(ctx, body, func(d api.Delta) {
		if d.Thinking != "" {
			s.live.pass(Thinking{Request: n, Text: d.Thinking})
		}
		if d.Text != "" {
			s.live.pass(Text{Request: n, Text: d.Text})
		}
	})
}
