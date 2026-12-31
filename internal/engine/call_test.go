package engine

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
)

func TestWhatACallMeans(t *testing.T) {
	for input, want := range map[string]log.Call{
		`{"command":"ls"}`: {Command: "ls"},
		`{"command":"ls","description":"List loaves"}`: {Command: "ls", Description: "List loaves"},
		`{"command":"ls","description":42}`:            {Command: "ls"},
		`{"command":"ls","wait":null}`:                 {Command: "ls"},
		`{"command":"ls","wait":"30"}`:                 {Command: "ls", Wait: 30},
		`{"command":"ls","wait":0.2}`:                  {Command: "ls", Wait: 1},
		`{"command":"ls","wait":0}`:                    {Command: "ls", Wait: 1},
		`{"command":"ls","wait":-4}`:                   {Command: "ls", Wait: 1},
		`{"command":"ls","wait":1e99}`:                 {Command: "ls", Wait: 1<<31 - 1},
		`{"command":"ls","wait":"a while"}`:            {Command: "ls"},
		`{"command":"ls","wait":[1],"x":"y"}`:          {Command: "ls"},
		`{"command":" "}`:                              {Bad: `{"command":" "}`},
		`{"cmd":"ls"}`:                                 {Bad: `{"cmd":"ls"}`},
		`{"command":["ls"]}`:                           {Bad: `{"command":["ls"]}`},
		`{"command":"ls`:                               {Bad: `{"command":"ls`},
		`["ls"]`:                                       {Bad: `["ls"]`},
		`null`:                                         {Bad: `null`},
		`ls`:                                           {Bad: `ls`},
	} {
		for _, name := range []string{"", "bash"} {
			if got := meant(log.Call{Tool: name, Input: json.RawMessage(input)}); !reflect.DeepEqual(got, want) {
				t.Errorf("%s\ngot  %+v\nwant %+v", input, got, want)
			}
		}
	}
	for input, bad := range map[string]bool{
		`{"command":"ls","a":[1.0]}`: false, `{}`: false, `["ls"]`: true, `null`: true, `{"command":"ls`: true,
	} {
		want := log.Call{ID: "x", Tool: "mcp", Input: json.RawMessage(input)}
		if bad {
			want = log.Call{ID: "x", Tool: "mcp", Bad: input}
		}
		if got := meant(log.Call{ID: "x", Tool: "mcp", Input: json.RawMessage(input)}); !reflect.DeepEqual(got, want) {
			t.Errorf("%s\ngot  %+v\nwant %+v", input, got, want)
		}
	}
}

func TestShellDescription(t *testing.T) {
	const args = `{"command":"echo rye","description":"Check the flour"}`
	b := newBakery(t, nil, fake.Reply{fake.Arguments(args)}, fake.Reply{fake.Text("Rye.")}, fake.Reply{fake.Text("Yes.")})
	c := b.create()
	c.say("Bake")
	c.ends(1)
	b.must(c.SetOptions(t.Context(), Options{Connection: "work", Model: "gardener-1"}))
	c.say("Again?")
	c.ends(2)
	events := c.closeAndCompare()
	if count(events, func(r Reply) bool {
		return len(r.Calls) == 1 && r.Calls[0].Command == "echo rye" && r.Calls[0].Description == "Check the flour"
	}) != 1 {
		t.Error("missing shell description on the recorded call")
	}
	if count(events, func(r CommandStarted) bool { return r.Command == "echo rye" }) != 1 {
		t.Error("description changed what ran")
	}
	posts := b.posts()
	if !strings.Contains(string(posts[0].Body), `"description":{"type":"string"`) {
		t.Error("missing optional description in bash schema")
	}
	if !strings.Contains(string(posts[2].Body), args) {
		t.Error("missing shell description after a model change")
	}
}

func TestUseless(t *testing.T) {
	both := []log.Tool{{Name: "bash"}, {Name: "mcp"}}
	for want, c := range map[string]struct {
		call  log.Call
		tools []log.Tool
	}{
		"":                                  {log.Call{Command: "ls"}, both},
		`[not run: there is no tool "mcp"]`: {log.Call{Tool: "mcp"}, both[:1]},
		`[not run: there is no tool "a \"b\" c". For a server's tool call mcp]`: {log.Call{Tool: "a\n\"b\"\nc", Bad: "{"}, both},
		`[not run: the arguments have no command: {"cmd":"ls"}]`:                {log.Call{Bad: `{"cmd":"ls"}`}, both},
		`[not run: the arguments are not a JSON object: ["ls"]]`:                {log.Call{Tool: "mcp", Bad: `["ls"]`}, both},
		`[not run: the arguments were not valid JSON: {]`:                       {log.Call{Tool: "mcp", Bad: `{`}, both},
	} {
		if got := useless(c.call, c.tools); got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
	}
	if got := useless(log.Call{Tool: "mcp", Input: json.RawMessage(`{}`)}, both); got != "" {
		t.Errorf("a good call gets %s", got)
	}
}

// A tool that the model made up is not run as a command, whatever its
// arguments are. The model is told so, and so is another one later.
func TestAToolThatIsNotThere(t *testing.T) {
	made := fake.Call{Tool: "show", Arguments: `{"command":"touch ran","path":"a <b>"}`}
	odd := fake.Call{Tool: "functions.bash", Arguments: `{"command":"touch ran"}`}
	b := newBakery(
		t, nil,
		fake.Reply{fake.Thinking("Hm"), made, fake.Command{Command: "echo rye"}, fake.Call{Tool: "a_b", Arguments: "{"}}, fake.Reply{fake.Text("Rye.")},
		fake.Reply{odd, odd}, fake.Reply{fake.Text("Oat.")}, fake.Reply{fake.Text("Yes.")},
	)
	c := b.create()
	c.say("Bake")
	if end := c.ends(1); end.How != "done" {
		t.Errorf("it ended as %+v, %v", end, end.Error)
	}
	b.checkPrefixes()
	b.must(c.SetOptions(t.Context(), Options{Connection: "work", Model: "gardener-1"}))
	c.say("And now?")
	c.ends(2)
	b.must(c.SetOptions(t.Context(), Options{Connection: "work", Model: "baker-1"}))
	c.say("Thanks")
	c.ends(3)
	if _, err := os.Stat(filepath.Join(b.folder, "ran")); err == nil {
		t.Error("it ran as a command")
	}
	got := told(c.closeAndCompare())
	want := "reply tool_use\nresult c1 not run [not run: there is no tool \"show\". For a server's tool call mcp]\ncommand\nresult c2 ended rye\n[exit 0, T s]\n" +
		"result c3 not run [not run: there is no tool \"a_b\". For a server's tool call mcp]\nrequest\nreply end Rye.\n"
	if !strings.Contains(got, want) {
		t.Errorf("got\n%s", got)
	}
	posts := b.posts()
	if own := string(posts[1].Body); !strings.Contains(own, `{"id":"toolu_01","input":{"command":"touch ran","path":"a <b>"},"name":"show","type":"tool_use"}`) {
		t.Errorf("the same model gets %s", own)
	}
	if other := string(posts[2].Body); !strings.Contains(other, `{"type":"tool_use","id":"c1","name":"show","input":{"command":"touch ran","path":"a <b>"}}`+
		`,{"type":"tool_use","id":"c2","name":"bash","input":{"command":"echo rye"}},{"type":"tool_use","id":"c3","name":"a_b","input":{}}`) {
		t.Errorf("another model gets %s", other)
	}
	if last := string(posts[4].Body); strings.Count(last, `"name":"functions_bash"`) != 2 {
		t.Errorf("the odd names go back in %s", last)
	}
}

// Some servers count the calls of each reply from the start. The same id and command
// in a later reply is another call, though one that a reply has twice is one.
func TestAnIDThatALaterReplyHasToo(t *testing.T) {
	const (
		call = `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_0","function":{"name":"bash","arguments":"{\"command\":\"printf x >>tally\"}"}}]}}]}

`
		end = `data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}

data: [DONE]

`
	)
	replies := make(chan string, 3)
	replies <- call + call + end
	replies <- call + end
	replies <- `data: {"choices":[{"index":0,"delta":{"content":"Done"},"finish_reason":"stop"}]}` + "\n\ndata: [DONE]\n\n"
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, <-replies)
	}))
	t.Cleanup(web.Close)
	b := newBakery(t, nil) // its server wants each id only once
	b.edit(func(c *Connection) { c.API, c.BaseURL = APIChat, web.URL })
	b.must(b.SetKey("work", []byte(secret)))
	c := b.create()
	c.asks("Count")
	tally, err := os.ReadFile(filepath.Join(b.folder, "tally"))
	if b.must(err); string(tally) != "xx" {
		t.Errorf("the tally is %q after two calls", tally)
	}
}
