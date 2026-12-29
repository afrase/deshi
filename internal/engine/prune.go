package engine

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/orderedjson"
	"github.com/afrase/deshi/internal/view"
)

// ShrinkByModel is Shrunk.Why when the model chose the outputs itself.
// Before and After are then zero: no request was refused or retried.
const ShrinkByModel = "model"

// PruneContextTool gives a host a tool to offer from ToolServer.Tools when
// the user allows it. Deshi handles the call on the calling session, without
// calling ToolServer.Call. A server that merely uses its name can't prune.
func PruneContextTool() Tool {
	return Tool{
		Name: "prune_context", prune: true,
		Description: `Omit large tool outputs from future requests. The transcript and files stay intact. ` +
			`Use only when context is tight. Changing cached input can increase cost and invalidate earlier reasoning. ` +
			`Call with {} to list candidates. Save useful facts first. ` +
			`Select up to 20 outputs once per turn with {"calls":["c1","c4"]}.`,
		Schema: json.RawMessage(`{"type":"object","properties":{"calls":{"type":"array","items":{"type":"string"},"minItems":1,"maxItems":20,"uniqueItems":true}},"additionalProperties":false}`),
	}
}

// pruneCalls accepts only the empty object (a list request) or a selection.
func pruneCalls(input json.RawMessage) ([]string, bool) {
	args, err := orderedjson.ParseObject(input)
	if err != nil || len(args) == 0 {
		return nil, err == nil
	}
	var calls []string
	if len(args) != 1 || json.Unmarshal(args.Get("calls"), &calls) != nil || len(calls) == 0 || len(calls) > 20 {
		return nil, false
	}
	return calls, true
}

// prune runs on the session's goroutine, after the call is in the log.
func (s *Session) prune(input json.RawMessage) (ToolResult, error) {
	t := s.turn
	if t.prune != nil {
		return ToolResult{Failed: true, Text: "Only one batch of outputs can be pruned per turn."}, nil
	}
	calls, valid := pruneCalls(input)
	if !valid {
		return ToolResult{Failed: true, Text: `Use {} to list or {"calls":["c1","c4"]} with up to 20 distinct call IDs.`}, nil
	}
	if calls == nil {
		return ToolResult{Text: s.candidates()}, nil
	}
	drop, ok := chosen(view.Prunable(s.records), calls)
	if !ok {
		return ToolResult{Failed: true, Text: "Nothing changed. Choose distinct IDs from the current list of completed outputs. Use {} to list them."}, nil
	}
	// Messages may require the latest thinking blocks verbatim until the
	// tool exchange is over. Don't change the prefix they were signed for.
	if t.plan.Options.API == string(APIMessages) && view.Proven(s.records).Carries {
		t.prune = calls
		return ToolResult{Text: "Queued. The outputs stay until this turn succeeds so the provider can verify its signed thinking."}, nil
	}
	if err := s.add(log.Shrink{Why: ShrinkByModel, Drop: drop}); err != nil {
		return ToolResult{}, err
	}
	t.prune = []string{}
	return ToolResult{Text: "Omitted the selected outputs from future requests. Their files and the transcript are unchanged."}, nil
}

// finishPruning rechecks the selection: a compaction or halving in this
// turn may already have removed some or all of it. Never log an empty
// shrink, which means to forget reasoning even without dropping outputs.
func (s *Session) finishPruning(t *turn) error {
	if len(t.prune) == 0 || t.end.How != log.EndDone {
		return nil
	}
	drop, _ := chosen(view.Prunable(s.records), t.prune)
	if len(drop) == 0 {
		return nil
	}
	return s.add(log.Shrink{Why: ShrinkByModel, Drop: drop})
}

// chosen returns the matching drops in log order. ok means every ID was
// eligible and given just once, as required when accepting a selection.
func chosen(all []view.Candidate, calls []string) (drop []log.Drop, ok bool) {
	n := 0
	for _, c := range all {
		if slices.Contains(calls, c.Call) {
			n++
			drop = append(drop, c.Drop...)
		}
	}
	return drop, n == len(calls)
}

// candidates gives the model a size estimate before it spends a cache hit.
func (s *Session) candidates() string {
	all := view.Prunable(s.records)
	if len(all) == 0 {
		return "No completed outputs large enough to prune."
	}
	var b strings.Builder
	if w := s.turn.plan.Options.Window; w > 0 {
		fmt.Fprintf(&b, "About %d tokens in context. Automatic compaction starts above %d.\n", view.Tokens(s.records), view.CompactAt(w))
	}
	b.WriteString("Oldest eligible outputs, up to 20 (ID, text bytes saved, images, call):")
	for _, c := range all[:min(len(all), 20)] {
		fmt.Fprintf(&b, "\n%s %d %d %s", c.Call, c.Bytes, c.Images, c.Title)
	}
	return b.String()
}
