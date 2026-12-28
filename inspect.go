package deshi

import (
	"context"
	"errors"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// ContextSection describes one retained piece. Tokens is an estimate.
// Text and Source may contain private data.
type ContextSection = view.Section

// ContextReport describes the retained context at a log record. Window
// and CompactAt are zero when the model's limit is unknown.
type ContextReport struct {
	At          int64            `json:"at"`
	Window      int64            `json:"window"`
	CompactAt   int64            `json:"compact_at"`
	Tokens      int64            `json:"tokens"`
	Sections    []ContextSection `json:"sections"`
	Categories  map[string]int64 `json:"categories"`
	Compactions []Compaction     `json:"compactions,omitempty"`
}

// Compaction marks a change of context on the current path. Inspect at
// Record-1 and Record to compare what was retained.
type Compaction struct {
	Record int64 `json:"record"`
	Before int64 `json:"before"`
	After  int64 `json:"after"`
}

// Inspect reads a chat at record at, or the latest for zero. It asks no
// server and runs nothing. Files, skills and command results are as logged.
func (h *Harness) Inspect(ctx context.Context, id string, at int64) (ContextReport, error) {
	rs, err := h.snapshot(ctx, id)
	if err != nil {
		return ContextReport{}, err
	}
	return inspect(rs, at)
}

// Snapshot reads both reports from the same log prefix. A reply that
// arrives meanwhile will appear in both reports on the next read.
func (s *Session) Snapshot(ctx context.Context) (ContextReport, Account, error) {
	rs, err := s.h.snapshot(ctx, s.id)
	if err != nil {
		return ContextReport{}, Account{}, err
	}
	c, err := inspect(rs, 0)
	if err != nil {
		return ContextReport{}, Account{}, err
	}
	return c, account(rs), nil
}

func inspect(rs []log.Record, at int64) (ContextReport, error) {
	if at < 0 || at > int64(len(rs)) {
		return ContextReport{}, errors.New("no such record in the chat")
	}
	if at != 0 {
		rs = rs[:at]
	}
	o, _ := lastOptions(rs)
	c := ContextReport{At: int64(len(rs)), Window: o.Window, CompactAt: compactAt(o.Window), Categories: map[string]int64{}}
	var err error
	c.Tokens, c.Sections, err = view.Inspect(rs)
	if err != nil {
		return ContextReport{}, err
	}
	for _, s := range c.Sections {
		c.Categories[s.Kind] += s.Tokens
	}
	for _, r := range view.Path(rs) {
		if v, ok := r.Body.(log.Compact); ok {
			c.Compactions = append(c.Compactions, Compaction{Record: r.N, Before: v.Before, After: v.After})
		}
	}
	return c, nil
}

// Inspect is Harness.Inspect for this session.
func (s *Session) Inspect(ctx context.Context, at int64) (ContextReport, error) {
	return s.h.Inspect(ctx, s.id, at)
}
