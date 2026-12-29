package completions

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

// reasoned is a reply as a server sent it, with fields that no documentation has.
const reasoned = `{"role":"assistant","content":"I'll look & see.","later":{"z":1,"a":[1.0]},"reasoning_content":"Rye <b>?",` +
	`"reasoning_details":[{"type":"reasoning.text","index":0,"text":"Rye <b>?","signature":"s1=="}],` +
	`"tool_calls":[{"id":"functions.bash:0","type":"function","function":{"name":"bash","arguments":"{\"wait\": 5, \"command\":\"ls <a>\"}"},"extra_content":{"sign":"x1=="}}]}`

func fullRequest() api.Request {
	call := view.Call{ID: "functions.bash:0", Tool: "bash", Command: "ls <a>", Wait: 5}
	back := view.Reply{Raw: json.RawMessage(reasoned), Text: "I'll look & see.", Calls: []view.Call{call}}
	changed, useless := back, back
	changed.NoReasoning = true
	useless.NoReasoning, useless.Forget = true, true
	result := []view.Result{{ID: call.ID, Text: "oven.go\n[exit 0, 0.1 s]"}}
	oven := &log.Image{File: "img/oven.png", Type: "image/png", Bytes: 9}
	return api.Request{
		Model: "baker-1", Effort: "high", Output: 64_000, Typed: true, Image: loadImage,
		Chat: view.Request{CacheKey: "chat-1", System: "You bake.", Tools: []log.Tool{bash}, Messages: []view.Message{
			{Parts: []view.Part{
				{Text: `<note kind="instructions" file="/bakery/AGENTS.md">Use rye.</note>`},
				{Image: &log.Image{File: "img/ab12.png", Type: "image/png", Bytes: 9}},
				{Text: "Fix the oven, \"please\"\u2028"},
			}},
			{Reply: &back},
			{Results: result, Parts: []view.Part{{Text: "Use port 4000 instead."}, {Text: "Now."}}},
			{Reply: &changed},
			{Results: result},
			{Reply: &useless},
			{Results: result, Parts: []view.Part{{Image: oven, Result: call.ID}}},
			{Reply: &view.Reply{Text: "Two at once.", Calls: []view.Call{
				{ID: "c3", Tool: "bash", Command: "make > log", Wait: 60}, {ID: "c4", Tool: "bash", Bad: true},
			}}},
			{Results: []view.Result{{ID: "c3", Text: ""}, {ID: "c4", Text: "[not run]"}}},
			{Reply: &view.Reply{Calls: []view.Call{
				{ID: "c123456789", Tool: "mcp", Input: json.RawMessage(`{"server":"oven","arguments":{"z":1.0,"a":"<b>"}}`)},
			}}},
			{Results: []view.Result{{ID: "c123456789", Text: "Baked"}}, Parts: []view.Part{
				{Image: oven, Result: "c123456789"}, {Text: "[an image was taken out]", Result: "c123456789"}, {Text: "And now?"},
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
	without := fullRequest()
	for _, f := range Optional {
		without.Without = append(without.Without, f.Name)
	}
	for name, c := range map[string]struct {
		request   api.Request
		extra     string
		reasoning string
	}{
		"full":     {fullRequest(), "", ""},
		"bare":     {bareRequest(), "null", ""},
		"no_calls": {inWords, "", ""},
		"without":  {without, "", ""},
		"extra":    {bareRequest(), `{"cache_control": null, "store": true, "thinking": {"type": "enabled"}}`, ""},
		"named":    {fullRequest(), "", "thoughts"},
		"none":     {fullRequest(), "", "none"},
	} {
		a := New(api.Connection{Extra: json.RawMessage(c.extra), Reasoning: c.reasoning})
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
		{reply(`[]`), "", "a reply's own JSON"},
		{reply(`{"role":"assistant","content":null,"reasoning":"Hm"}`), "", "a reply has nothing to send back"},
		{bareRequest(), `[]`, "the connection's extra fields: it is not a JSON object"},
	} {
		got, err := New(api.Connection{Extra: json.RawMessage(c.extra)}).Build(c.request)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("got %s, %v, want %q", got, err, c.want)
		}
	}
}

func TestCustomReasoningField(t *testing.T) {
	raw := view.Reply{Raw: json.RawMessage(`{"role":"assistant","content":"Done.","reasoning_content":"Checking.","tool_calls":[{"id":"a"}]}`)}
	empty := view.Reply{Raw: json.RawMessage(`{"role":"assistant","content":"Done."}`)}
	converted := view.Reply{Text: "Done.", Calls: []view.Call{{ID: "c1", Tool: "bash", Input: json.RawMessage("{}")}}}
	for _, tc := range []struct {
		reply view.Reply
		want  string
	}{
		{raw, `{"role":"assistant","content":"Done.","tool_calls":[{"id":"a"}],"thoughts":"Checking."}`},
		{empty, `{"role":"assistant","content":"Done.","thoughts":""}`},
		{converted, `{"role":"assistant","content":"Done.","tool_calls":[{"id":"c00000001","type":"function","function":{"name":"bash","arguments":"{}"}}],"thoughts":""}`},
	} {
		r := bareRequest()
		r.Chat.Messages = append(r.Chat.Messages, view.Message{Reply: &tc.reply})
		body, err := New(api.Connection{Reasoning: "thoughts"}).Build(r)
		if err != nil {
			t.Fatal(err)
		}
		var request struct{ Messages []json.RawMessage }
		if err := json.Unmarshal(body, &request); err != nil {
			t.Fatal(err)
		}
		if got := string(request.Messages[2]); got != tc.want {
			t.Errorf("got  %s\nwant %s", got, tc.want)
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
