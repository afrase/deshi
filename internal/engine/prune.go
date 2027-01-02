package engine

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/orderedjson"
	"github.com/afrase/deshi/internal/prompts"
	"github.com/afrase/deshi/internal/view"
)

// ShrinkByModel is Shrunk.Why when the model chose the outputs itself.
// Before and After are then zero: no request was refused or retried.
const ShrinkByModel = "model"

const pruneBatchSize = 100

// PruneContextTool gives a host a tool to offer from ToolServer.Tools when
// the user allows it. Deshi handles the call on the calling session, without
// calling ToolServer.Call. A server that merely uses its name can't prune.
func PruneContextTool() Tool {
	return Tool{
		Name: "prune_context", prune: true,
		Description: prompts.PruneContext(pruneBatchSize),
		Schema:      json.RawMessage(fmt.Sprintf(`{"type":"object","properties":{"calls":{"type":"array","items":{"type":"string"},"minItems":1,"maxItems":%d,"uniqueItems":true}},"additionalProperties":false}`, pruneBatchSize)),
	}
}

// pruneIDs is a set of call IDs, from one selection or all queued batches.
type pruneIDs map[string]bool

// pruneCalls accepts only the empty object (a list request) or a selection.
func pruneCalls(input json.RawMessage) (pruneIDs, bool) {
	args, err := orderedjson.ParseObject(input)
	if err != nil || len(args) == 0 {
		return nil, err == nil
	}
	var calls []string
	if len(args) != 1 || json.Unmarshal(args.Get("calls"), &calls) != nil || len(calls) == 0 || len(calls) > pruneBatchSize {
		return nil, false
	}
	ids := make(pruneIDs, len(calls))
	for _, id := range calls {
		ids[id] = true
	}
	return ids, len(ids) == len(calls)
}

// prune runs on the session's goroutine, after the call is in the log.
func (s *Session) prune(input json.RawMessage) (ToolResult, error) {
	calls, valid := pruneCalls(input)
	if !valid {
		return ToolResult{Failed: true, Text: fmt.Sprintf(`Use {} to list or {"calls":["c1","c4"]} with up to %d distinct call IDs.`, pruneBatchSize)}, nil
	}
	t := s.turn
	all := view.Prunable(s.records)
	// A queued output is still in the request, but cannot be chosen twice.
	if t.prune != nil {
		all = slices.DeleteFunc(all, func(c view.Candidate) bool { return t.prune[c.Call] })
	}
	if calls == nil {
		return ToolResult{Text: s.candidates(all)}, nil
	}
	drop, ok := calls.drops(all)
	if !ok {
		return ToolResult{Failed: true, Text: "Nothing changed. Choose distinct IDs from the current list of completed outputs. Use {} to list them."}, nil
	}
	// Messages may require the latest thinking blocks verbatim until the
	// tool exchange is over. Don't change the prefix they were signed for.
	if t.prune == nil && t.plan.Options.API == string(APIMessages) && view.Proven(s.records).Carries {
		t.prune = make(pruneIDs)
	}
	if t.prune != nil {
		maps.Copy(t.prune, calls)
		return ToolResult{Text: "Queued. The outputs stay until this turn succeeds so the provider can verify its signed thinking."}, nil
	}
	if err := s.add(log.Shrink{Why: ShrinkByModel, Drop: drop}); err != nil {
		return ToolResult{}, err
	}
	return ToolResult{Text: "Omitted the selected outputs from future requests. Their files and the transcript are unchanged."}, nil
}

// finishPruning rechecks the selection: a compaction or halving in this
// turn may already have removed some or all of it. Never log an empty
// shrink, which means to forget reasoning even without dropping outputs.
func (s *Session) finishPruning(t *turn) error {
	if len(t.prune) == 0 || t.end.How != log.EndDone {
		return nil
	}
	drop, _ := t.prune.drops(view.Prunable(s.records))
	if len(drop) == 0 {
		return nil
	}
	return s.add(log.Shrink{Why: ShrinkByModel, Drop: drop})
}

// drops returns the matching drops in log order. ok means every ID is eligible.
func (calls pruneIDs) drops(all []view.Candidate) (drop []log.Drop, ok bool) {
	n := 0
	for _, c := range all {
		if calls[c.Call] {
			n++
			drop = append(drop, c.Drop...)
		}
	}
	return drop, n == len(calls)
}

// candidates gives the model a size estimate before it spends a cache hit.
func (s *Session) candidates(all []view.Candidate) string {
	if len(all) == 0 {
		return "No eligible outputs left to prune."
	}
	var b strings.Builder
	if w := s.turn.plan.Options.Window; w > 0 {
		fmt.Fprintf(&b, "About %d tokens in context. Automatic compaction starts above %d.\n", view.Tokens(s.records), view.CompactAt(w))
	}
	n := min(len(all), pruneBatchSize)
	fmt.Fprintf(&b, "Oldest eligible outputs, %d of %d (ID, text bytes saved, images, call):", n, len(all))
	for _, c := range all[:n] {
		fmt.Fprintf(&b, "\n%s %d %d %s", c.Call, c.Bytes, c.Images, c.Title)
	}
	return b.String()
}

// canPrune checks the same offers as the server notes. A tool with the
// same name from another server doesn't grant permission.
func (s *Session) canPrune() bool {
	for _, o := range s.offers {
		if o.listed && slices.ContainsFunc(o.tools, func(t Tool) bool { return t.prune }) {
			return true
		}
	}
	return false
}

// tellContext records only the highest threshold reached by this request.
func (s *Session) tellContext(tokens, window int64) error {
	limit := view.CompactAt(window)
	level := contextLevel(tokens, limit)
	if level == 0 || !s.canPrune() || level <= lastContextLevel(s.records) {
		return nil
	}
	text := fmt.Sprintf("About %d of %d context tokens used. Automatic compaction starts above %d tokens.", tokens, window, limit)
	if level == 95 {
		text += " Automatic compaction is near."
	}
	if level >= 85 {
		text += " Consider using prune_context to omit old tool outputs you no longer need."
	}
	return s.add(log.Input{
		Steered: true,
		Notes:   []string{view.Tag("context-usage", nil, text)},
		Told:    &log.Told{ContextPercent: level},
	})
}

func contextLevel(tokens, limit int64) int {
	if limit > 0 {
		for _, level := range []int{95, 85, 70} {
			if tokens*100 >= limit*int64(level) {
				return level
			}
		}
	}
	return 0
}

// Follow rewinds and don't repeat a warning on retries or after reopening.
func lastContextLevel(records []log.Record) int {
	for _, r := range slices.Backward(view.Path(records)) {
		switch b := r.Body.(type) {
		case log.Input:
			if b.Told != nil && b.Told.ContextPercent != 0 {
				return b.Told.ContextPercent
			}
		case log.Compact, log.Shrink:
			return 0
		}
	}
	return 0
}
