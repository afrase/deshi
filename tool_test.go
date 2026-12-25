package deshi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
)

// oven is a tool server of the host. It writes down what it is called with.
type oven struct {
	name string
	call func(ctx context.Context, tool string) (ToolResult, error) // nil: every tool says "Baked."

	mu    sync.Mutex
	about string
	tools []Tool
	err   error
	calls []string
}

func (o *oven) Name() string { return o.name }

func (o *oven) Tools(context.Context) (about string, tools []Tool, err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.about, o.tools, o.err
}

func (o *oven) Call(ctx context.Context, tool string, arguments json.RawMessage) (ToolResult, error) {
	o.mu.Lock()
	o.calls = append(o.calls, tool+string(arguments))
	o.mu.Unlock()
	if o.call != nil {
		return o.call(ctx, tool)
	}
	return ToolResult{Text: "Baked."}, nil
}

func (o *oven) called() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.calls)
}

func (o *oven) change(about string, tools ...Tool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.about, o.tools = about, tools
}

var (
	bakeTool = Tool{
		Name: "bake", Description: "Bakes loaves.\nNever at night.",
		Schema: json.RawMessage(`{"type":"object","properties":{"loaves":{"type":"integer"},"flour":{"type":"string"}},"required":["loaves"]}`),
	}
	cleanTool = Tool{Name: "clean", Description: "Cleans the oven."}
)

func newOven(call func(ctx context.Context, tool string) (ToolResult, error)) *oven {
	return &oven{name: "oven", about: "The oven of the shop", tools: []Tool{cleanTool, bakeTool}, call: call}
}

// uses is a call of the tool mcp.
func uses(arguments string) fake.Part { return fake.Call{Tool: "mcp", Arguments: arguments} }

// The definition goes into every request of a chat for good, so it changes only
// on purpose.
func TestTheToolForServers(t *testing.T) {
	const want = `{"name":"mcp","description":"Uses the tool servers that the servers notes name. With ` + "`server`" + ` alone it lists that server's tools. ` +
		"With `tool` too it explains that tool and its arguments. With `arguments` too it calls the tool." + `","input_schema":{"type":"object",` +
		`"properties":{"server":{"type":"string"},"tool":{"type":"string"},"arguments":{"type":"object","description":"The tool's own arguments; {} if it takes none."}},` +
		`"required":["server"],"additionalProperties":false}}`
	b := newBakery(t, nil, fake.Reply{fake.Text("Yes.")})
	b.create().asks("Bake") // a chat without servers has it too
	if body := string(b.last().Body); !strings.Contains(body, `},`+want+`],"messages"`) {
		t.Errorf("the request is %s", body)
	}
}

// Each thing the model may ask of the tool, with what it reads then and what
// the server is called with.
func TestACallToAServer(t *testing.T) {
	const explained = "oven: bake\nBakes loaves.\nNever at night.\nIts arguments as a JSON Schema: "
	schema := string(bakeTool.Schema)
	for name, c := range map[string]struct {
		input string
		call  func(context.Context, string) (ToolResult, error)
		want  string
		calls []string
	}{
		"a call":              {`{"server":"oven","tool":"bake","arguments":{"loaves": 2}}`, nil, "command\nresult c1 ended Baked.\n[done in T s]", []string{`bake{"loaves": 2}`}},
		"the object as text":  {`{"server":"oven","tool":"bake","arguments":"{\"loaves\":\"<2>\"}"}`, nil, "command\nresult c1 ended Baked.\n[done in T s]", []string{`bake{"loaves":"<2>"}`}},
		"no arguments needed": {`{"server":"oven","tool":"clean","arguments":{}}`, nil, "command\nresult c1 ended Baked.\n[done in T s]", []string{`clean{}`}},
		"the list": {
			`{"server":"oven"}`, nil,
			"result c1 ended oven: The oven of the shop.\n- bake(loaves: integer, flour?): Bakes loaves. Never at night.\n- clean(): Cleans the oven.\n[to have one explained, give its name as `tool`]", nil,
		},
		"a tool explained":          {`{"server":"oven","tool":"bake"}`, nil, "result c1 ended " + explained + schema + "\nTo call it, give its `arguments` too.", nil},
		"arguments left empty":      {`{"server":"oven","tool":"bake","arguments":""}`, nil, "result c1 ended " + explained + schema + "\nTo call it, give its `arguments` too.", nil},
		"a tool that takes none":    {`{"server":"oven","tool":"clean","arguments":null}`, nil, "result c1 ended oven: clean\nCleans the oven.\nIt takes no arguments.\nCall it with `arguments` {}.", nil},
		"an argument is missing":    {`{"server":"oven","tool":"bake","arguments":{"flour":"rye"}}`, nil, "result c1 not run " + explained + schema + "\n[not run: \"loaves\" is missing]", nil},
		"arguments of another kind": {`{"server":"oven","tool":"bake","arguments":[2]}`, nil, "result c1 not run " + explained + schema + "\n[not run: `arguments` is not a JSON object]", nil},
		"no such server":            {`{"server":"mill","tool":"bake","arguments":{}}`, nil, `result c1 not run [not run: there is no server "mill". There are: oven, shed]`, nil},
		"no such tool":              {`{"server":"oven","tool":"slice","arguments":{}}`, nil, `result c1 not run [not run: oven has no tool "slice". It has: bake, clean]`, nil},
		"no names":                  {`{"server":["oven"]}`, nil, "result c1 not run [not run: `server` and `tool` have to be names]", nil},
		"no list":                   {`{"server":"shed","tool":"bake","arguments":{}}`, nil, "result c1 not run [not run: shed gave no list of its tools: locked]", nil},
		"the tool failed": {
			`{"server":"oven","tool":"clean","arguments":{}}`,
			func(context.Context, string) (ToolResult, error) {
				return ToolResult{Text: "Too hot.\n", Failed: true}, nil
			},
			"command\nresult c1 ended Too hot.\n[the tool reported an error, T s]", []string{`clean{}`},
		},
		"it gave nothing": {
			`{"server":"oven","tool":"clean","arguments":{}}`, func(context.Context, string) (ToolResult, error) { return ToolResult{}, nil },
			"command\nresult c1 ended [done in T s]", []string{`clean{}`},
		},
		"the call broke off": {
			`{"server":"oven","tool":"clean","arguments":{}}`, func(context.Context, string) (ToolResult, error) { return ToolResult{}, fmt.Errorf("no\n%s", "power.") },
			"command\nresult c1 unknown [broke off after T s: no power. It may or may not have been done]", []string{`clean{}`},
		},
		"a panic": {
			`{"server":"oven","tool":"clean","arguments":{}}`, func(context.Context, string) (ToolResult, error) { panic("crumbs") },
			"command\nresult c1 unknown [broke off after T s: a fault in the program: its own log says more. It may or may not have been done]", []string{`clean{}`},
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, fake.Reply{fake.Thinking("Hm"), uses(c.input), fake.Command{Command: "echo rye"}}, fake.Reply{fake.Text("Yes.")}, fake.Reply{fake.Text("Yes.")})
			server := newOven(c.call)
			chat := b.create()
			chat.Serve(&oven{name: "shed", err: errors.New("locked")}, server, &oven{name: "oven"})
			chat.asks("Bake")
			chat.asks("And now?")
			b.checkPrefixes()
			got := told(chat.closeAndCompare())
			if want := "reply tool_use\n" + c.want + "\ncommand\nresult c2 ended rye\n[exit 0, T s]\nrequest\nreply end Yes.\nend done\nturn"; !strings.Contains(got, want) {
				t.Errorf("got\n%s\nwant\n%s", got, want)
			}
			if calls := server.called(); !slices.Equal(calls, c.calls) {
				t.Errorf("the server was called with %q, not %q", calls, c.calls)
			}
			if strings.Contains(b.diary.String(), "crumbs") {
				t.Errorf("the words of the panic are in %s", b.diary)
			}
		})
	}
}

// What the host sees of a call to a server and of a mere look.
func TestTheEventsOfACall(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{uses(`{"server":"oven","tool":"clean"}`), uses(`{"server":"oven","tool":"clean","arguments":{}}`)}, fake.Reply{fake.Text("Yes.")})
	c := b.create()
	c.Serve(newOven(func(context.Context, string) (ToolResult, error) { return ToolResult{Text: "Hot", Failed: true}, nil }))
	c.asks("Clean it")
	var got []Body
	for _, e := range c.closeAndCompare() {
		switch b := e.Body.(type) {
		case CommandStarted:
			if b.Started.IsZero() {
				t.Error("it began at no time")
			}
			b.Started = e.Time
			got = append(got, CommandStarted{Call: b.Call, Server: b.Server, Tool: b.Tool, Output: b.Output})
		case CommandResult:
			b.Took, b.Text = 0, ""
			got = append(got, b)
		case Reply:
			if len(b.Calls) == 2 && (b.Calls[1].Tool != "mcp" || string(b.Calls[1].Input) != `{"server":"oven","tool":"clean","arguments":{}}`) {
				t.Errorf("the calls are %+v", b.Calls)
			}
		default:
		}
	}
	want := []Body{
		CommandResult{Call: "c1", How: "ended", Output: "out/c1.txt"},
		CommandStarted{Call: "c2", Server: "oven", Tool: "clean", Output: "out/c2.txt"},
		CommandResult{Call: "c2", How: "ended", Failed: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

// All of a result is in a file, and the model gets as much as may stand in a
// chat with its model. A long line is no reason to cut it.
func TestALongResult(t *testing.T) {
	line := `{"loaves":"` + strings.Repeat("rye ", 5000) + `"}`
	long := strings.Repeat("rye\n", 40_000)
	b := newBakery(t, nil, fake.Reply{uses(`{"server":"oven","tool":"clean","arguments":{}}`), uses(`{"server":"oven","tool":"bake","arguments":{"loaves":1}}`)}, fake.Reply{fake.Text("Yes.")})
	c := b.create()
	c.Serve(newOven(func(_ context.Context, tool string) (ToolResult, error) {
		return ToolResult{Text: map[string]string{"clean": line, "bake": long}[tool]}, nil
	}))
	c.asks("Bake")
	var results []log.Result
	for _, r := range readLog(t, c.dir) {
		if result, ok := r.Body.(log.Result); ok {
			results = append(results, result)
		}
	}
	if got := results[0].Text; !strings.HasPrefix(got, line+"\n[done in ") {
		t.Errorf("of one long line the model gets %d of %d bytes", len(got), len(line))
	}
	got := results[1].Text
	if len(got) > 150_000 || len(got) < 140_000 || !strings.Contains(got, `bytes left out. All of it is in "$DESHI_CHAT/out/c2.txt" ...]`) || !strings.Contains(got, "rye\n[done in ") {
		t.Errorf("of a long text the model gets %d bytes, that end with %s", len(got), lastOf(got))
	}
	for i, want := range []string{line, long} {
		if data, err := os.ReadFile(filepath.Join(c.dir, "out", fmt.Sprintf("c%d.txt", i+1))); err != nil || string(data) != want {
			t.Errorf("the file of c%d has %d bytes, %v", i+1, len(data), err)
		}
	}
}

// A result whose file can't be written still gets to the model, which is told.
func TestAResultWithoutItsFile(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{uses(`{"server":"oven","tool":"clean","arguments":{}}`)}, fake.Reply{fake.Text("Yes.")})
	c := b.create()
	c.Serve(newOven(nil))
	b.must(os.RemoveAll(filepath.Join(c.dir, "out")))
	c.asks("Bake")
	if got := told(c.events()); !strings.Contains(got, "result c1 ended Baked.\n[done in T s. Not all of its output was kept]\nrequest") {
		t.Errorf("got\n%s", got)
	}
}

// Stop and Close don't wait for a server that heeds nothing.
func TestStopDuringACall(t *testing.T) {
	for name, c := range map[string]struct {
		end  func(*chat) error
		want string
	}{
		"Stop":  {func(c *chat) error { return c.Stop(c.b.t.Context()) }, "[stopped by the user after T s. It may or may not have been done]\nresult c2 not run [not run: the user pressed Stop]\nend stopped"},
		"Close": {func(c *chat) error { return c.Close(c.b.t.Context()) }, "[stopped after T s: the program was closed. It may or may not have been done]\nresult c2 not run [not run: the program was closed]\nend interrupted"},
	} {
		t.Run(name, func(t *testing.T) {
			forever := make(chan struct{})
			defer close(forever)
			b := newBakery(t, nil, fake.Reply{uses(`{"server":"oven","tool":"clean","arguments":{}}`), fake.Command{Command: "touch never"}})
			chat := b.create()
			server := newOven(func(ctx context.Context, _ string) (ToolResult, error) {
				<-forever
				return ToolResult{Text: "Late.", Failed: ctx.Err() == nil}, nil
			})
			chat.Serve(server)
			chat.say("Bake")
			chat.wait("call", func([]Event) bool { return len(server.called()) == 1 })
			// StopCommand must not say that it is gone.
			if err := chat.StopCommand(t.Context(), "c1"); err == nil || err.Error() != "a call to a tool server is ended only by Stop" {
				t.Errorf("StopCommand: %v", err)
			}
			b.must(chat.StopCommand(t.Context(), "c2")) // this one hasn't begun
			b.must(c.end(chat))
			chat.ends(1)
			if got := told(chat.events()); !strings.HasSuffix(got, "\nresult c1 stopped "+c.want) {
				t.Errorf("got\n%s", got)
			}
		})
	}
}

// A server that gives no answer to what it has can be stopped too, and then
// nothing was asked of it.
func TestStopDuringALook(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{uses(`{"server":"mute"}`)})
	c := b.create()
	mute := &muteServer{asked: make(chan struct{}, 1)}
	mute.answers.Store(1) // before the message
	c.Serve(mute)
	c.say("Bake")
	<-mute.asked
	b.must(c.Stop(t.Context()))
	c.ends(1)
	if got := told(c.events()); !strings.HasSuffix(got, "\nreply tool_use\nresult c1 not run [not run: the user pressed Stop]\nend stopped") {
		t.Errorf("got\n%s", got)
	}
}

// muteServer says so many times what it has, and then only when nobody waits
// for it any more.
type muteServer struct {
	answers atomic.Int32
	asked   chan struct{}
}

func (m *muteServer) Name() string { return "mute" }

func (m *muteServer) Tools(ctx context.Context) (about string, tools []Tool, err error) {
	if m.answers.Add(-1) >= 0 {
		return "", nil, nil
	}
	m.asked <- struct{}{}
	<-ctx.Done()
	return "", nil, ctx.Err()
}

func (m *muteServer) Call(context.Context, string, json.RawMessage) (ToolResult, error) {
	return ToolResult{}, nil
}

// A tool that has not begun when its call is called off never does, and then
// the model reads that.
func TestACallThatIsCalledOffBeforeItBegins(t *testing.T) {
	b := newBakery(t, nil)
	c := b.create()
	server := newOven(nil)
	stopped := &turn{end: &log.End{How: log.EndStopped}}
	for why, want := range map[error]log.Result{
		nil:          {Call: "c1", How: log.HowNotRun, Text: "[not run: the user pressed Stop]"},
		errTakenBack: {Call: "c1", How: log.HowStopped, Text: "[taken back: the user sent a message instead]"},
	} {
		ctx, cancel := context.WithCancelCause(t.Context())
		cancel(why)
		c.do(func() { c.turn = stopped })
		got := c.carryOut(ctx, cancel, stopped, "c1", &errand{server: served{server, "oven"}, tool: cleanTool, arguments: []byte(`{}`)})
		c.do(func() { c.turn = nil })
		if got.Took = 0; !reflect.DeepEqual(got, want) {
			t.Errorf("got %+v", got)
		}
	}
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		began := false
		if _, err := away(ctx, c.Session, func() (int, error) { began = true; return 1, nil }); !errors.Is(err, errNotBegun) {
			t.Errorf("got %v", err)
		}
		synctest.Wait() // for the goroutine to end
		if began {
			t.Error("it began")
		}
	})
	if calls := server.called(); calls != nil {
		t.Errorf("it was called: %q", calls)
	}
}
