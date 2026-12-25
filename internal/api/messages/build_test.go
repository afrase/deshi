package messages

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

var tool = log.Tool{
	Name: "bash", Description: "Runs a <command>.",
	Schema: json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"},"wait":{"type":"integer"}},"required":["command"],"additionalProperties":false}`),
}

func loadImage(i log.Image) ([]byte, error) { return []byte("the bytes of " + i.File), nil }

func fullRequest() api.Request {
	raw := `[{"type":"thinking","thinking":"","signature":"s1=="},{"type":"redacted_thinking","data":"r1"},` +
		`{"type":"text","text":"I'll look & see."},{"type":"later","new":{"z":1,"a":[1.0]}},` +
		`{"type":"tool_use","id":"toolu_01","name":"bash","input":{"wait": 5, "command":"ls <a>"},"caller":{"type":"direct"}}]`
	call := view.Call{ID: "toolu_01", Tool: "bash", Command: "ls <a>", Wait: 5}
	return api.Request{
		Model: "baker-1", Effort: "high", Output: 64_000, Adaptive: true, Image: loadImage,
		Chat: view.Request{CacheKey: "chat-1", System: "You bake.", Tools: []log.Tool{tool}, Messages: []view.Message{
			{Parts: []view.Part{
				{Text: `<note kind="instructions" file="/bakery/AGENTS.md">Use rye.</note>`},
				{Image: &log.Image{File: "img/ab12.png", Type: "image/png", Bytes: 9}},
				{Text: "Fix the oven, \"please\"\u2028"},
			}},
			{Reply: &view.Reply{Raw: json.RawMessage(raw), Text: "I'll look & see.", Calls: []view.Call{call}}},
			{Results: []view.Result{{ID: "toolu_01", Text: "oven.go\n[exit 0, 0.1 s]"}}, Parts: []view.Part{{Text: "Use port 4000 instead."}}},
			{Reply: &view.Reply{Raw: json.RawMessage(raw), NoReasoning: true, Text: "I'll look & see.", Calls: []view.Call{call}}},
			{Results: []view.Result{{ID: "toolu_01", Text: "left out"}}},
			{Reply: &view.Reply{Text: "Two at once.", Calls: []view.Call{
				{ID: "c3", Tool: "bash", Command: "make > log", Wait: 60}, {ID: "c4", Tool: "bash", Command: "ls"}, {ID: "c5", Tool: "bash", Bad: true},
				{ID: "c6", Tool: "mcp", Input: json.RawMessage(`{"server":"oven","arguments":{"z":1.0,"a":"<b>"}}`)}, {ID: "c7", Tool: "mcp", Bad: true},
			}}},
			{Results: []view.Result{{ID: "c3", Text: "[exit 0, 1.0 s]"}, {ID: "c4", Text: "[no output, exit 0, 0.1 s]"}, {ID: "c5", Text: "[not run]"}, {ID: "c6", Text: "Baked"}, {ID: "c7", Text: "[not run]"}}},
		}},
	}
}

func bareRequest() api.Request {
	return api.Request{Model: "baker-0", Chat: view.Request{
		System: "You bake.", Tools: []log.Tool{tool}, Messages: []view.Message{{Parts: []view.Part{{Text: "Hello"}}}},
	}}
}

// The files in testdata are laid out for reading. The bytes sent are those
// without the space between the tokens.
func TestGoldenBytes(t *testing.T) {
	inWords := bareRequest()
	inWords.NoCalls = true
	for name, c := range map[string]struct {
		request api.Request
		extra   string
	}{
		"full":     {fullRequest(), ""},
		"bare":     {bareRequest(), "null"},
		"no_calls": {inWords, ""},
		"extra":    {bareRequest(), `{"cache_control": null, "max_tokens": 9, "metadata": {"user_id": "baker"}, "thinking": null}`},
	} {
		golden, err := os.ReadFile(filepath.Join("testdata", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var want bytes.Buffer
		if err := json.Compact(&want, golden); err != nil {
			t.Fatal(err)
		}
		a := New(api.Connection{Extra: json.RawMessage(c.extra)})
		for range 3 {
			got, err := a.Build(c.request)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want.Bytes()) {
				t.Fatalf("%s:\ngot  %s\nwant %s", name, got, want.Bytes())
			}
		}
	}
}

func TestBuildFails(t *testing.T) {
	lost := fullRequest()
	lost.Image = func(log.Image) ([]byte, error) { return nil, errors.New("it is gone") }
	reply := func(raw string) api.Request {
		r := bareRequest()
		r.Chat.Messages = append(r.Chat.Messages, view.Message{Reply: &view.Reply{Raw: json.RawMessage(raw), NoReasoning: true}})
		return r
	}
	for _, c := range []struct {
		request     api.Request
		extra, want string
	}{
		{lost, "", "image img/ab12.png: it is gone"},
		{reply(`{}`), "", "a reply's own JSON"},
		{reply(`[1]`), "", "a reply's own JSON"},
		{reply(`[{"type":"thinking"}]`), "", "a reply has nothing to send back"},
		{bareRequest(), `[]`, "the connection's extra fields: it is not a JSON object"},
	} {
		got, err := New(api.Connection{Extra: json.RawMessage(c.extra)}).Build(c.request)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("got %s, %v, want %q", got, err, c.want)
		}
	}
}
