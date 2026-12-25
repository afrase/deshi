package view

import (
	"encoding/json"
	"slices"

	"github.com/afrase/deshi/internal/log"
)

// Proof is what the server has shown since the model was picked last.
type Proof struct {
	Effort   bool // it answered a request, so it takes the effort
	Thinking bool // it answered one that had the model's own thinking in it
	Carries  bool // the next request has some in it
}

// Proven reads it off the path.
//
// The first answer proves nothing about thinking. A gateway that translates
// may give thinking without a signature, and refuse it when it comes back.
func Proven(records []log.Record) Proof {
	last, _, _ := picked(records)
	by := pickedBy(records)
	var p Proof
	answered := func(n int64) {
		if n > last.N {
			p.Effort = true
			p.Thinking = p.Thinking || p.Carries
		}
	}
	for _, r := range Path(records) {
		switch b := r.Body.(type) {
		case log.Compact:
			if b.Request != 0 {
				answered(r.N)
			}
			p.Carries = false
		case log.Shrink:
			p.Carries = false
		case log.Reply:
			if !b.Cut || b.Text != "" {
				answered(r.N)
			}
			if b.By == by && !leftOut(b) && hasThinking(b.Raw) {
				p.Carries = true
			}
		default:
		}
	}
	return p
}

// leftOut says that a reply is never sent back. No server takes an empty
// message, and a refused one is refused again.
func leftOut(r log.Reply) bool {
	return r.Stop == log.StopRefusal || blank(r.Text) && len(r.Calls) == 0
}

func hasThinking(raw json.RawMessage) bool {
	var blocks []struct{ Type string }
	_ = json.Unmarshal(raw, &blocks) // a cut reply has none
	return slices.ContainsFunc(blocks, func(b struct{ Type string }) bool {
		return b.Type == "thinking" || b.Type == "redacted_thinking"
	})
}
