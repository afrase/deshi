package report

import "github.com/afrase/deshi/internal/log"

// Spending groups recorded requests across the chats still on disk.
// Folders are the working directories in the logs, without resolving
// worktrees or looking at the projects themselves.
type Spending struct {
	Activity  Activity          `json:"activity"`
	Total     Totals            `json:"total"`
	Folders   map[string]Totals `json:"folders"`
	Providers map[string]Totals `json:"providers"`
}

// Ledger groups work across chats without keeping each chat's records.
type Ledger struct {
	Spending
	work activitySum
}

// NewLedger starts with empty groups, even if there are no chats.
func NewLedger() *Ledger {
	return &Ledger{Spending: Spending{Folders: map[string]Totals{}, Providers: map[string]Totals{}}}
}

// Add counts a chat once under its folder and each of its providers.
func (l *Ledger) Add(folder string, a Account) {
	l.work.merge(a.Activity)
	l.Activity = l.work.Activity
	l.Total.merge(a.Total)
	combine(l.Folders, folder, a.Total)
	for name, t := range a.Providers {
		combine(l.Providers, name, t)
	}
}

func combine(groups map[string]Totals, key string, t Totals) {
	a := groups[key]
	a.merge(t)
	groups[key] = a
}

func (s *Totals) merge(t Totals) {
	AddUsage(&s.Usage, (*log.Usage)(&t.Usage))
	s.Requests += t.Requests
	s.Missing += t.Missing
	s.Estimated += t.Estimated
	s.Unpriced += t.Unpriced
	s.ModelMS += t.ModelMS
	s.ShellMS += t.ShellMS
	s.MCPMS += t.MCPMS
}
