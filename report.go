package deshi

import (
	"context"

	"github.com/afrase/deshi/internal/engine"
	"github.com/afrase/deshi/internal/report"
	"github.com/afrase/deshi/internal/view"
)

// ContextSection describes one retained piece. Tokens is an estimate.
// Text and Source may contain private data.
type ContextSection = view.Section

// ContextReport describes the retained context at a log record. Window
// and CompactAt are zero when the model's limit is unknown.
type ContextReport = report.ContextReport

// Compaction marks a change of context on the current path. Inspect at
// Record-1 and Record to compare what was retained.
type Compaction = report.Compaction

// Activity counts work in the session log. Token figures estimate text and
// images delivered by the harness, once per result, before later compaction.
type Activity = report.Activity

// SkillActivity counts explicit /name loads and the tokens in their notes.
type SkillActivity = report.SkillActivity

// ToolActivity separates local discovery, calls and rejected attempts.
// StartupMS is included in time spent waiting. Repeats are per session.
type ToolActivity = report.ToolActivity

// Totals count attempts, including ones for which the server gave no
// usage. Unpriced includes those. Cost and Estimate are separate USD sums.
type Totals = report.Totals

// Account is the work paid for here. A fork inherits context, never spend.
// Rewinds leave costs in place. A request for a summary is in its own turn
// or the turn it interrupted. Ask is deliberately outside the chat's log.
type Account = report.Account

// TurnSpend groups attempts under the model chosen for a turn.
type TurnSpend = report.TurnSpend

// RequestSpend is one request. Status is "pending", "reply", "cut",
// "compact" or "void". A void try may still have been billed. Totals gives
// the same counts for one request as for a whole turn.
type RequestSpend = report.RequestSpend

// Spending groups recorded requests across the chats still on disk.
// Folders are the working directories in the logs, without resolving
// worktrees or looking at the projects themselves.
type Spending = report.Spending

// CapabilityReport compares today's inventory with the notes retained at At.
// Incomplete means at least one source couldn't be read.
type CapabilityReport = engine.CapabilityReport

// SkillCapability gives a skill in search order and what the model was told.
type SkillCapability = engine.SkillCapability

// ServerCapability omits the settings, which can contain credentials.
type ServerCapability = engine.ServerCapability

// CapabilityTool is a published definition. Treat its contents as untrusted.
type CapabilityTool = engine.CapabilityTool

// Inspect reads a chat at record at, or the latest for zero. It asks no
// server and runs nothing. Files, skills and command results are as logged.
func (h *Harness) Inspect(ctx context.Context, id string, at int64) (ContextReport, error) {
	return h.core.Inspect(ctx, id, at)
}

// Snapshot reads both reports from the same log prefix. A reply that
// arrives meanwhile will appear in both reports on the next read.
func (s *Session) Snapshot(ctx context.Context) (ContextReport, Account, error) {
	return s.core.Snapshot(ctx)
}

// Inspect is Harness.Inspect for this session.
func (s *Session) Inspect(ctx context.Context, at int64) (ContextReport, error) {
	return s.core.Inspect(ctx, at)
}

// Accounting reads a snapshot without opening a session or repairing a
// crash. It works even if another program has the chat open.
func (h *Harness) Accounting(ctx context.Context, id string) (Account, error) {
	return h.core.Accounting(ctx, id)
}

// Accounting reads the session's complete spending history.
func (s *Session) Accounting(ctx context.Context) (Account, error) {
	return s.core.Accounting(ctx)
}

// AccountingAt reads spending through the last event of a History read.
// A follower can then add usage from later events exactly once.
func (s *Session) AccountingAt(ctx context.Context, at int64) (Account, error) {
	return s.core.AccountingAt(ctx, at)
}

// Spending reads each chat in turn. A read failure is an error rather
// than a silently incomplete bill.
func (h *Harness) Spending(ctx context.Context) (Spending, error) {
	return h.core.Spending(ctx)
}

// Capabilities reads the current inventory without opening the chat,
// contacting MCP servers or connecting to a model.
func (h *Harness) Capabilities(ctx context.Context, id string) (CapabilityReport, error) {
	return h.core.Capabilities(ctx, id)
}

// Capabilities also includes the host's tool definitions and the state of
// this chat's connections. Use zero for the latest record.
func (s *Session) Capabilities(ctx context.Context, at int64) (CapabilityReport, error) {
	return s.core.Capabilities(ctx, at)
}
