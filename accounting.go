package deshi

import (
	"context"
	"errors"
	"time"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// Totals count attempts, including ones for which the server gave no
// usage. Unpriced includes those. Cost and Estimate are separate USD sums.
type Totals struct {
	Usage
	Requests  int   `json:"requests"`
	Missing   int   `json:"missing"`
	Unpriced  int   `json:"unpriced"`
	Estimated int   `json:"estimated_requests"` // includes estimates of zero
	ModelMS   int64 `json:"model_ms"`
	ShellMS   int64 `json:"shell_ms"`
	MCPMS     int64 `json:"mcp_ms"`
}

// Account is the work paid for here. A fork inherits context, never spend.
// Rewinds leave costs in place. A request for a summary is in its own turn
// or the turn it interrupted. Ask is deliberately outside the chat's log.
type Account struct {
	Activity  Activity          `json:"activity"`
	Total     Totals            `json:"total"`
	Turns     []TurnSpend       `json:"turns"`
	Providers map[string]Totals `json:"providers"`
}

// TurnSpend groups attempts under the model chosen for a turn.
type TurnSpend struct {
	Turn       int            `json:"turn"`
	Connection string         `json:"connection"`
	Model      string         `json:"model"`
	Cause      string         `json:"cause,omitempty"`
	Title      string         `json:"title,omitempty"` // the start of its first message
	Started    time.Time      `json:"started"`
	ElapsedMS  int64          `json:"elapsed_ms"`
	How        string         `json:"how"`
	Rewound    bool           `json:"rewound,omitempty"`
	Total      Totals         `json:"total"`
	Attempts   []RequestSpend `json:"attempts"`
}

// RequestSpend is one request. Status is "pending", "reply", "cut",
// "compact" or "void". A void try may still have been billed.
type RequestSpend struct {
	Request   int64  `json:"request"`
	For       string `json:"for"`
	Status    string `json:"status"`
	Retry     bool   `json:"retry,omitempty"`
	Rewound   bool   `json:"rewound,omitempty"`
	Bytes     int64  `json:"bytes"`
	ElapsedMS int64  `json:"elapsed_ms"`
	Usage     *Usage `json:"usage,omitempty"`
}

// Accounting reads a snapshot without opening a session or repairing a
// crash. It works even if another program has the chat open.
func (h *Harness) Accounting(ctx context.Context, id string) (Account, error) {
	rs, err := h.snapshot(ctx, id)
	if err != nil {
		return Account{}, err
	}
	return account(rs), nil
}

func (h *Harness) snapshot(ctx context.Context, id string) ([]log.Record, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := h.dir(id)
	if err != nil {
		return nil, err
	}
	l, rs, err := log.Open(dir)
	if err != nil {
		return nil, err
	}
	if err := errors.Join(l.ReadOnly(), l.Close(), ctx.Err()); err != nil {
		return nil, err
	}
	if len(rs) == 0 {
		return nil, errors.New("the chat has no records")
	}
	return rs, nil
}

// Accounting reads the session's complete spending history.
func (s *Session) Accounting(ctx context.Context) (Account, error) {
	return s.h.Accounting(ctx, s.id)
}

// AccountingAt reads spending through the last event of a History read.
// A follower can then add usage from later events exactly once.
func (s *Session) AccountingAt(ctx context.Context, at int64) (Account, error) {
	rs, err := s.h.snapshot(ctx, s.id)
	if err != nil {
		return Account{}, err
	}
	if at <= 0 || at > int64(len(rs)) {
		return Account{}, errors.New("no such record in the chat")
	}
	return account(rs[:at]), nil
}

func account(rs []log.Record) Account {
	var a Account
	active := map[int64]bool{}
	for _, r := range view.Path(rs) {
		active[r.N] = true
	}
	var from int64
	if s, ok := rs[0].Body.(log.Session); ok && s.From != nil {
		from = s.From.At
	}
	// A historical read of a fork can end inside its copied prefix.
	if from < int64(len(rs)) {
		a.Activity = activity(rs[from:])
	}
	var options log.Options
	var t *TurnSpend
	var ledger receipts
	for _, r := range rs {
		switch b := r.Body.(type) {
		case log.Options:
			options = b
		case log.Turn:
			if r.N <= from {
				continue
			}
			a.Turns = append(a.Turns, TurnSpend{Turn: b.Turn, Connection: options.Connection, Model: options.Model,
				Cause: b.Cause, Started: r.Time, How: "running", Rewound: !active[r.N]})
			t = &a.Turns[len(a.Turns)-1]
			ledger = receipts{}
		default:
			if t != nil {
				ledger.take(t, r, active[r.N])
			}
		}
	}
	a.Providers = map[string]Totals{}
	for i := range a.Turns {
		t := &a.Turns[i]
		sum := a.Providers[t.Connection]
		t.count(&a.Total, &sum)
		a.Providers[t.Connection] = sum
	}
	return a
}

// Only one model request can be in flight at a time.
type receipts struct {
	sent time.Time
	mcp  string
}

func (l *receipts) take(t *TurnSpend, r log.Record, retained bool) {
	switch b := r.Body.(type) {
	case log.Input:
		if t.Title == "" && !b.Steered { // what is said meanwhile didn't begin it
			t.Title = log.Title(b.Text)
		}
	case log.Request:
		n := len(t.Attempts)
		retry := n > 0 && t.Attempts[n-1].Status == "void"
		l.sent = r.Time
		t.Attempts = append(t.Attempts, RequestSpend{Request: r.N, Rewound: !retained, Bytes: b.Bytes, For: b.For, Status: "pending", Retry: retry})
	case log.Reply:
		status := "reply"
		if b.Cut {
			status = "cut"
		}
		l.finish(t, b.Request, r.Time, status, b.Usage)
	case log.Void:
		l.finish(t, b.Request, r.Time, "void", b.Usage)
	case log.Compact:
		l.finish(t, b.Request, r.Time, "compact", b.Usage)
	case log.Command:
		if b.Server != "" {
			l.mcp = b.Call
		}
	case log.Result:
		if b.Call == l.mcp || b.LookupMS > 0 {
			t.Total.MCPMS += b.Took + b.LookupMS
		} else {
			t.Total.ShellMS += b.Took
		}
	case log.End:
		t.How = b.How
		t.ElapsedMS = max(0, r.Time.Sub(t.Started).Milliseconds())
	default:
	}
}

func (l *receipts) finish(t *TurnSpend, n int64, at time.Time, status string, u *log.Usage) {
	if n == 0 || len(t.Attempts) == 0 {
		return
	}
	r := &t.Attempts[len(t.Attempts)-1]
	if r.Request != n {
		return
	}
	r.Status, r.Usage, r.ElapsedMS = status, (*Usage)(u), max(0, at.Sub(l.sent).Milliseconds())
}

func (t *TurnSpend) count(totals ...*Totals) {
	for _, s := range totals {
		s.ShellMS += t.Total.ShellMS
		s.MCPMS += t.Total.MCPMS
	}
	for _, r := range t.Attempts {
		t.Total.count(r)
		for _, s := range totals {
			s.count(r)
		}
	}
}

func (s *Totals) count(r RequestSpend) {
	s.Requests++
	s.ModelMS += r.ElapsedMS
	u := r.Usage
	if u == nil {
		s.Missing++
		s.Unpriced++
		return
	}
	if u.PriceSource != "" {
		s.Estimated++
	} else if u.Cost == 0 && !u.Free {
		s.Unpriced++
	}
	s.add((*log.Usage)(u))
}

// Totals gives the same counts for one attempt as for a whole turn.
func (r RequestSpend) Totals() Totals {
	var t Totals
	t.count(r)
	return t
}

// Spending groups recorded requests across the chats still on disk.
// Folders are the working directories in the logs, without resolving
// worktrees or looking at the projects themselves.
type Spending struct {
	Activity  Activity          `json:"activity"`
	Total     Totals            `json:"total"`
	Folders   map[string]Totals `json:"folders"`
	Providers map[string]Totals `json:"providers"`
}

// Spending reads each chat in turn. A read failure is an error rather
// than a silently incomplete bill.
func (h *Harness) Spending(ctx context.Context) (Spending, error) {
	chats, err := h.List(ctx, "")
	if err != nil {
		return Spending{}, err
	}
	out := Spending{Folders: map[string]Totals{}, Providers: map[string]Totals{}}
	var work activitySum
	for _, chat := range chats {
		a, err := h.Accounting(ctx, chat.ID)
		if err != nil {
			return Spending{}, err
		}
		work.merge(a.Activity)
		out.Total.merge(a.Total)
		combine(out.Folders, chat.Folder, a.Total)
		for name, t := range a.Providers {
			combine(out.Providers, name, t)
		}
	}
	out.Activity = work.Activity
	return out, nil
}

func combine(groups map[string]Totals, key string, t Totals) {
	a := groups[key]
	a.merge(t)
	groups[key] = a
}

func (s *Totals) merge(t Totals) {
	s.add((*log.Usage)(&t.Usage))
	s.Requests += t.Requests
	s.Missing += t.Missing
	s.Estimated += t.Estimated
	s.Unpriced += t.Unpriced
	s.ModelMS += t.ModelMS
	s.ShellMS += t.ShellMS
	s.MCPMS += t.MCPMS
}
