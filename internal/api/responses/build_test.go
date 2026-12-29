package responses

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

var update = flag.Bool("update", false, "write the files in testdata anew")

var bash = log.Tool{
	Name: "bash", Description: "Runs a <command>.",
	Schema: json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"},"wait":{"type":"integer"}},"required":["command"],"additionalProperties":false}`),
}

func loadImage(i log.Image) ([]byte, error) { return []byte("the bytes of " + i.File), nil }

// reasoned is a reply as a server sent it, with an item that this code doesn't
// know.
const reasoned = `[{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":"e1=="},` +
	`{"type":"message","id":"msg_1","role":"assistant","status":"completed","phase":"commentary","content":[{"type":"output_text","text":"I'll look & see.","annotations":[]}]},` +
	`{"type":"later","id":"x_1","new":{"z":1,"a":[1.0]}},` +
	`{"type":"function_call","id":"fc_1","call_id":"call_1","name":"bash","arguments":"{\"wait\": 5, \"command\":\"ls <a>\"}","status":"completed"}]`

func fullRequest() api.Request {
	call := view.Call{ID: "call_1", Tool: "bash", Command: "ls <a>", Wait: 5}
	// Here the server gave its reasoning only a name.
	kept := strings.Replace(reasoned, `,"encrypted_content":"e1=="`, "", 1)
	oven := &log.Image{File: "img/oven.png", Type: "image/png", Bytes: 9}
	return api.Request{
		Model: "baker-1", Effort: "high", Output: 64_000, Typed: true, Image: loadImage,
		Chat: view.Request{CacheKey: "chat-1", System: "You bake.", Tools: []log.Tool{bash}, Messages: []view.Message{
			{Parts: []view.Part{
				{Text: `<note kind="instructions" file="/bakery/AGENTS.md">Use rye.</note>`},
				{Image: &log.Image{File: "img/ab12.png", Type: "image/png", Bytes: 9}},
				{Text: "Fix the oven, \"please\"\u2028"},
			}},
			{Reply: &view.Reply{Raw: json.RawMessage(reasoned), Text: "I'll look & see.", Calls: []view.Call{call}}},
			{Results: []view.Result{{ID: "call_1", Text: "oven.go\n[exit 0, 0.1 s]"}}, Parts: []view.Part{{Text: "Use port 4000 instead."}}},
			{Reply: &view.Reply{Raw: json.RawMessage(reasoned), NoReasoning: true, Text: "I'll look & see.", Calls: []view.Call{call}}},
			{Results: []view.Result{{ID: "call_1", Text: "left out"}}},
			{Reply: &view.Reply{Raw: json.RawMessage(kept), Text: "I'll look & see.", Calls: []view.Call{call}}},
			{Results: []view.Result{{ID: "call_1", Text: ""}}},
			{Reply: &view.Reply{Text: "Two at once.", Calls: []view.Call{
				{ID: "c3", Tool: "bash", Command: "make > log", Wait: 60}, {ID: "c4", Tool: "bash", Bad: true},
				{ID: "c5", Tool: "mcp", Input: json.RawMessage(`{"server":"oven","arguments":{"z":1.0,"a":"<b>"}}`)},
			}}},
			{Results: []view.Result{{ID: "c3", Text: "[exit 0, 1.0 s]"}, {ID: "c4", Text: "[not run]"}, {ID: "c5", Text: "Baked"}}, Parts: []view.Part{
				{Image: oven, Result: "c5"}, {Text: "[an image was taken out]", Result: "c5"}, {Text: "And now?"},
			}},
		}},
	}
}

func bareRequest() api.Request {
	return api.Request{Model: "baker-0", Output: 8000, Chat: view.Request{
		CacheKey: "chat-0", System: "You bake.", Tools: []log.Tool{bash}, Messages: []view.Message{{Parts: []view.Part{{Text: "Hello"}}}},
	}}
}

// The files in testdata are laid out for reading. The bytes sent are those
// without the space between the tokens.
func TestGoldenBytes(t *testing.T) {
	inWords := bareRequest()
	inWords.NoCalls = true
	without := bareRequest()
	for _, f := range Optional {
		without.Without = append(without.Without, f.Name)
	}
	for name, c := range map[string]struct {
		request api.Request
		extra   string
	}{
		"full":     {fullRequest(), ""},
		"bare":     {bareRequest(), "null"},
		"no_calls": {inWords, ""},
		"without":  {without, ""},
		"extra":    {bareRequest(), `{"cache_control": null, "metadata": {"user_id": "baker"}, "reasoning": {"summary": "detailed"}}`},
	} {
		a := New(api.Connection{Extra: json.RawMessage(c.extra)})
		file := filepath.Join("testdata", name+".json")
		if *update {
			got, err := a.Build(c.request)
			if err != nil {
				t.Fatal(err)
			}
			var laidOut bytes.Buffer
			if err := errors.Join(json.Indent(&laidOut, got, "", "  "), os.WriteFile(file, append(laidOut.Bytes(), '\n'), 0o600)); err != nil {
				t.Fatal(err)
			}
		}
		golden, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var want bytes.Buffer
		if err := json.Compact(&want, golden); err != nil {
			t.Fatal(err)
		}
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
		{reply(`[{"type":"reasoning"}]`), "", "a reply has nothing to send back"},
		{bareRequest(), `[]`, "the connection's extra fields: it is not a JSON object"},
	} {
		got, err := New(api.Connection{Extra: json.RawMessage(c.extra)}).Build(c.request)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("got %s, %v, want %q", got, err, c.want)
		}
	}
}

// A model that caches a chat unasked isn't asked to. All else stays as it is.
func TestAutoCache(t *testing.T) {
	r := bareRequest()
	a := New(api.Connection{})
	asked, err := a.Build(r)
	if err != nil {
		t.Fatal(err)
	}
	r.AutoCache = true
	unasked, err := a.Build(r)
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.Replace(string(asked), `,"cache_control":{"type":"ephemeral"}`, "", 1); string(unasked) != want || want == string(asked) {
		t.Errorf("got %s", unasked)
	}
}
