package engine

import (
	"reflect"
	"testing"
	"time"

	"github.com/afrase/deshi/internal/log"
)

func TestEachRecordHasItsEvent(t *testing.T) {
	noon := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	usage := Usage{Input: 1, CacheRead: 2, CacheWrite: 3, Output: 4, Thinking: 5, Cost: 0.5}
	logged := log.Usage(usage)
	exit := 3
	for _, c := range []struct {
		body log.Body
		want Body
	}{
		{log.Session{ID: "a", Folder: "/src"}, Started{ID: "a", Folder: "/src"}},
		{log.Session{ID: "b", From: &log.From{ID: "a", At: 88}}, Started{ID: "b", From: "a", At: 88}},
		{
			log.Options{Connection: "work", Model: "baker-1", Effort: "high", Window: 9, Output: 8, Refused: "max"},
			OptionsChanged{Connection: "work", Model: "baker-1", Effort: "high", Refused: "max", Limits: Limits{Window: 9, Output: 8}},
		},
		{log.Turn{Turn: 2, Cause: "command ended", Program: "shop"}, TurnStarted{Turn: 2, Cause: "command ended", Program: "shop"}},
		{log.Turn{Turn: 3, Cause: "compact", Hint: "Rye"}, TurnStarted{Turn: 3, Cause: "compact", Hint: "Rye"}},
		{
			log.Input{ID: "p1", Text: "Bake", Steered: true, Notes: []string{"n"}, Images: []log.Image{{File: "img/a.png", Type: "image/png"}}},
			Input{ID: "p1", Text: "Bake", Steered: true, Notes: []string{"n"}, Images: []InputImage{{File: "img/a.png", Type: "image/png"}}},
		},
		{log.Request{Bytes: 7, For: log.ForCompact}, RequestStarted{Bytes: 7, For: "compact"}},
		{
			log.Void{Request: 5, Usage: &logged, Again: noon, Error: log.Error{
				Kind: "overloaded", Status: 529, Code: "busy", Param: "input", Message: "Busy", RequestID: "r1", RetryAfter: 1500,
			}},
			RequestVoid{Request: 5, Usage: &usage, Again: noon, Error: Error{
				Kind: "overloaded", Status: 529, Code: "busy", Param: "input", Message: "Busy", RequestID: "r1", RetryAfter: 1500 * time.Millisecond,
			}},
		},
		{
			log.Reply{Request: 7, Text: "Yes", Thinking: "Hm", Stop: log.StopToolUse, Cut: true, Usage: &logged, Calls: []log.Call{
				{Call: "c1", ID: "x", Command: "ls"}, {Call: "c2", ID: "y", Tool: "mcp", Input: []byte(`{}`)},
			}},
			Reply{Request: 7, Text: "Yes", Thinking: "Hm", Stop: "tool_use", Cut: true, Usage: &usage, Calls: []Call{
				{Call: "c1", Command: "ls"}, {Call: "c2", Tool: "mcp", Input: []byte(`{}`)},
			}},
		},
		{
			log.Command{Call: "c1", Command: "ls", PID: 4242, Start: noon, Out: "out/c1.txt"},
			CommandStarted{Call: "c1", Command: "ls", PID: 4242, Started: noon, Output: "out/c1.txt"},
		},
		{
			log.Result{Call: "c1", How: log.HowEnded, Exit: &exit, Took: 20, Text: "rye", Left: true},
			CommandResult{Call: "c1", How: "ended", Exit: &exit, Took: 20 * time.Millisecond, Text: "rye", Left: true},
		},
		{
			log.Command{Call: "c2", Server: "oven", Tool: "bake", Start: noon, Out: "out/c2.txt"},
			CommandStarted{Call: "c2", Server: "oven", Tool: "bake", Started: noon, Output: "out/c2.txt"},
		},
		{
			log.Result{Call: "c2", How: log.HowEnded, Text: "[done]", Failed: true, Images: []log.Image{{File: "img/a.png", Type: "image/png"}}, Out: "out/c2.txt"},
			CommandResult{Call: "c2", How: "ended", Text: "[done]", Failed: true, Images: []InputImage{{File: "img/a.png", Type: "image/png"}}, Output: "out/c2.txt"},
		},
		{
			log.Ended{Call: "c1", How: log.HowStopped, Took: 20, Left: true, Reason: "the disk is full"},
			CommandEnded{Call: "c1", How: "stopped", Took: 20 * time.Millisecond, Left: true, Reason: "the disk is full"},
		},
		{
			log.Shrink{Why: "413", Before: 9, After: 4, Drop: []log.Drop{{N: 4, Image: new(0)}, {N: 4, Image: new(1)}, {N: 6}}},
			Shrunk{Why: "413", Before: 9, After: 4, Images: 2, Outputs: 1},
		},
		{
			log.Shrink{New: true, Why: "400", Before: 9, After: 4, Drop: []log.Drop{{N: 1, Image: new(int)}}},
			Shrunk{New: true, Why: "400", Before: 9, After: 4, Images: 1},
		},
		{
			log.Compact{Request: 7, By: log.CompactByUser, How: log.CompactModel, Text: "So far", Before: 9, After: 4, Usage: &logged},
			Compacted{Request: 7, By: "user", How: "model", Text: "So far", Before: 9, After: 4, Usage: &usage},
		},
		{log.Rewind{To: 88, Undo: true}, Rewound{To: 88, Undo: true}},
		{log.End{Turn: 2, How: log.EndDone}, TurnEnded{Turn: 2, How: "done"}},
		{log.End{Turn: 2, How: log.EndFailed, Error: &log.Error{Kind: "refused"}}, TurnEnded{Turn: 2, How: "failed", Error: &Error{Kind: "refused"}}},
	} {
		got, ok := eventOf(log.Record{N: 3, Time: noon, Body: c.body})
		if want := (Event{N: 3, Time: noon, Body: c.want}); !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("got  %+v\nwant %+v", got, want)
		}
	}
	if e, ok := eventOf(log.Record{N: 3, Body: log.Unknown{Kind: "weather"}}); ok {
		t.Errorf("an unknown record has the event %+v", e)
	}
}
