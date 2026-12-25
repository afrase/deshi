package view

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/afrase/deshi/internal/log"
)

// Proof is what the server has shown of the options that were picked last.
type Proof struct {
	Effort   bool // it answered a request, so it takes the effort
	Thinking bool // it answered one that had the model's own thinking in it
	Carries  bool // the next request has some in it
}

// Proven reads it off the path.
//
// The first answer proves nothing about thinking. A gateway that translates
// may give thinking without a signature, and refuse it when it comes back.
//
// Another effort has to be proven anew, but what was shown of thinking stays.
func Proven(records []log.Record) Proof {
	effort, thinking := since(records)
	by := pickedBy(records)
	var p Proof
	answered := func(n int64) {
		p.Effort = p.Effort || n > effort
		p.Thinking = p.Thinking || n > thinking && p.Carries
	}
	for _, r := range Path(records) {
		switch b := r.Body.(type) {
		case log.Compact:
			if b.Request != 0 {
				answered(r.N)
			}
			p.Carries = false
		case log.Shrink:
			p.Carries = p.Carries && b.New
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

// since gives the records after which an answer counts: for the effort the last
// options, for thinking the last that changed the model or whether it is asked
// to think.
func since(records []log.Record) (effort, thinking int64) {
	var was log.Options
	for _, r := range records {
		if o, ok := r.Body.(log.Options); ok {
			if thinking == 0 || o.API != was.API || o.URL != was.URL || o.Model != was.Model || o.Adaptive != was.Adaptive {
				thinking = r.N
			}
			effort, was = r.N, o
		}
	}
	return effort, thinking
}

// leftOut says that a reply is never sent back. No server takes an empty
// message, and a refused one is refused again.
func leftOut(r log.Reply) bool {
	return r.Stop == log.StopRefusal || blank(r.Text) && len(r.Calls) == 0
}

// hasThinking says whether a reply has something of the model's thinking to go
// back. In the lists of two APIs that is an item of its own, and in the one message
// of the third a field.
func hasThinking(raw json.RawMessage) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) == nil {
		for name := range fields {
			if IsThought(name) {
				return true
			}
		}
		return false
	}
	var blocks []struct{ Type string }
	_ = json.Unmarshal(raw, &blocks) // a cut reply has none
	return slices.ContainsFunc(blocks, func(b struct{ Type string }) bool {
		return b.Type == "thinking" || b.Type == "redacted_thinking" || b.Type == "reasoning"
	})
}

// IsThought says whether a field of a message in Chat Completions has the model's
// thinking. The API has none for it, and every server has its own.
func IsThought(field string) bool {
	return strings.HasPrefix(field, "reasoning") || strings.HasPrefix(field, "thinking")
}

// IsBound says whether such a field is tied to what stands before it, by a
// signature. The others are only words, and some servers miss them if they don't
// come back.
func IsBound(field string) bool { return field == "reasoning_details" || field == "thinking_blocks" }
