package engine

import (
	"context"
	"errors"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/report"
)

// Accounting reads a snapshot without opening a session or repairing a
// crash. It works even if another program has the chat open.
func (h *Harness) Accounting(ctx context.Context, id string) (report.Account, error) {
	rs, err := h.snapshot(ctx, id)
	if err != nil {
		return report.Account{}, err
	}
	return report.Accounting(rs), nil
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
func (s *Session) Accounting(ctx context.Context) (report.Account, error) {
	return s.h.Accounting(ctx, s.id)
}

// AccountingAt reads spending through the last event of a History read.
// A follower can then add usage from later events exactly once.
func (s *Session) AccountingAt(ctx context.Context, at int64) (report.Account, error) {
	rs, err := s.h.snapshot(ctx, s.id)
	if err != nil {
		return report.Account{}, err
	}
	if at <= 0 || at > int64(len(rs)) {
		return report.Account{}, errors.New("no such record in the chat")
	}
	return report.Accounting(rs[:at]), nil
}

// Spending reads each chat in turn. A read failure is an error rather
// than a silently incomplete bill.
func (h *Harness) Spending(ctx context.Context) (report.Spending, error) {
	chats, err := h.List(ctx, "")
	if err != nil {
		return report.Spending{}, err
	}
	ledger := report.NewLedger()
	for _, chat := range chats {
		a, err := h.Accounting(ctx, chat.ID)
		if err != nil {
			return report.Spending{}, err
		}
		ledger.Add(chat.Folder, a)
	}
	return ledger.Spending, nil
}

// Inspect reads a chat at record at, or the latest for zero. It asks no
// server and runs nothing. Files, skills and command results are as logged.
func (h *Harness) Inspect(ctx context.Context, id string, at int64) (report.ContextReport, error) {
	rs, err := h.snapshot(ctx, id)
	if err != nil {
		return report.ContextReport{}, err
	}
	return report.Inspect(rs, at)
}

// Snapshot reads both reports from the same log prefix. A reply that
// arrives meanwhile will appear in both reports on the next read.
func (s *Session) Snapshot(ctx context.Context) (report.ContextReport, report.Account, error) {
	rs, err := s.h.snapshot(ctx, s.id)
	if err != nil {
		return report.ContextReport{}, report.Account{}, err
	}
	c, err := report.Inspect(rs, 0)
	if err != nil {
		return report.ContextReport{}, report.Account{}, err
	}
	return c, report.Accounting(rs), nil
}

// Inspect is Harness.Inspect for this session.
func (s *Session) Inspect(ctx context.Context, at int64) (report.ContextReport, error) {
	return s.h.Inspect(ctx, s.id, at)
}
