package report

import (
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

// Inspect describes the context at a record, or at the end of the log for zero.
func Inspect(rs []log.Record, at int64) (ContextReport, error) {
	if at < 0 || at > int64(len(rs)) {
		return ContextReport{}, errors.New("no such record in the chat")
	}
	if at != 0 {
		rs = rs[:at]
	}
	_, o, _ := view.Picked(rs)
	c := ContextReport{At: int64(len(rs)), Window: o.Window, CompactAt: view.CompactAt(o.Window), Categories: map[string]int64{}}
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
