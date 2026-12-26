package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/sys/unix"

	"github.com/afrase/deshi/internal/mcp/mcptest"
)

func TestMain(m *testing.M) {
	mcptest.Main()
	firstPause, maxPause = 10*time.Millisecond, 20*time.Millisecond
	m.Run()
}

// way is one to reach the test's server.
type way string

const (
	program way = "program"
	events  way = "events"
	asJSON  way = "json"
)

var ways = []way{program, events, asJSON}

// visit is a server, and a connection to it that ends with the test.
type visit struct {
	*Client

	journal *mcptest.Journal
	server  *mcptest.Server // of one behind an address
	changed chan struct{}   // gets a word when the tools have changed
}

// configOf gives what reaches a new server.
func configOf(t *testing.T, w way, script mcptest.Script) (Config, *visit) {
	t.Helper()
	v := &visit{journal: mcptest.NewJournal(t), changed: make(chan struct{}, 100)}
	config := Config{Client: "bakery", Version: "1", Changed: func() { v.changed <- struct{}{} }}
	if w == program {
		script.Journal = v.journal.Address
		path, env := script.Command(t)
		config.Command, config.Dir = path, t.TempDir()
		config.Env = slices.Concat(env, []string{"PATH=" + os.Getenv("PATH"), "OVEN=hot"})
		return config, v
	}
	script.JSON = w == asJSON
	v.server = mcptest.NewServer(script, v.journal)
	config.URL = serve(t, v.server) + "/mcp"
	return config, v
}

// serve gives the address of a handler that ends with the test.
func serve(t *testing.T, handler http.Handler) string {
	t.Helper()
	s := httptest.NewServer(handler)
	t.Cleanup(func() {
		s.CloseClientConnections()
		s.Close()
	})
	return s.URL
}

func open(t *testing.T, config Config, v *visit) *visit {
	t.Helper()
	client, err := Connect(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	v.Client = client
	return v
}

func connect(t *testing.T, w way, script mcptest.Script) *visit {
	t.Helper()
	config, v := configOf(t, w, script)
	return open(t, config, v)
}

func (v *visit) call(t *testing.T, tool, arguments string) Result {
	t.Helper()
	r, err := v.Call(t.Context(), tool, json.RawMessage(arguments), nil)
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	return r
}

// fails calls a tool that gives no result.
func (v *visit) fails(ctx context.Context, t *testing.T, tool string) *Error {
	t.Helper()
	r, err := v.Call(ctx, tool, nil, nil)
	return failure(t, r, err)
}

func failure(t *testing.T, r any, err error) *Error {
	t.Helper()
	e, ok := errors.AsType[*Error](err)
	if !ok {
		t.Fatalf("no failure: %+v, %v", r, err)
	}
	return e
}

// wait may be called in any goroutine, so it only marks the test as failed.
func wait(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Error("no end of the wait for " + what)
	}
}

func set[T any](t *testing.T, variable *T, value T) {
	t.Helper()
	old := *variable
	*variable = value
	t.Cleanup(func() { *variable = old })
}

func TestEras(t *testing.T) {
	for _, w := range ways {
		for _, era := range []string{"", "old", "new"} {
			t.Run(string(w)+" "+era, func(t *testing.T) {
				v := connect(t, w, mcptest.Script{Era: era, About: " Knows the meadow.\n"})
				if v.About() != "Knows the meadow." {
					t.Errorf("about: %q", v.About())
				}
				var names []string
				for _, tool := range v.Tools() {
					names = append(names, tool.Name)
				}
				if !slices.Equal(names, mcptest.Tools) {
					t.Errorf("tools: %q", names)
				}
				if r := v.call(t, "echo", `{"text": "a <b> & 9007199254740993"}`); r.Text != "a <b> & 9007199254740993" || r.Failed {
					t.Errorf("echo: %+v", r)
				}
				if r := v.call(t, "count", ""); r.Text != "2" {
					t.Errorf("count: %+v", r)
				}
				asked := map[string]int{"initialize": 1, "server/discover": 0}
				if era == "new" {
					asked = map[string]int{"server/discover": 1}
				}
				for method, times := range asked {
					if n := v.journal.Count(method); n != times {
						t.Errorf("%s came %d times: %q", method, n, v.journal.Lines())
					}
				}
			})
		}
	}
}

func TestPages(t *testing.T) {
	v := connect(t, program, mcptest.Script{Extra: 5, Page: 4})
	if tools := v.Tools(); len(tools) != len(mcptest.Tools)+5 || tools[len(tools)-1].Name != "extra_5" || tools[len(tools)-1].Description != "One more" {
		t.Errorf("tools: %+v", tools)
	}
	config, _ := configOf(t, program, mcptest.Script{Endless: true})
	c, err := Connect(t.Context(), config)
	if e := failure(t, c, err); e.Text != "the list of its tools has no end" || !e.NotRun {
		t.Errorf("without an end: %+v", e)
	}
}

func TestSchemaKeepsTheOrderOfWhatIsNeeded(t *testing.T) {
	v := connect(t, program, mcptest.Script{})
	want := `{"properties":{"text":{"type":"string"},"at":{"type":"integer"},"tone":{"type":"string"}},"required":["text"],"type":"object"}`
	if got := string(v.Tools()[0].Schema); got != want {
		t.Errorf("schema: %s", got)
	}
}

func TestChanges(t *testing.T) {
	for _, w := range []way{program, events} {
		for _, era := range []string{"old", "new"} {
			t.Run(string(w)+" "+era, func(t *testing.T) {
				v := connect(t, w, mcptest.Script{Era: era})
				if w == events || era == "new" {
					v.journal.Wait(t, "listening", 1)
				}
				v.call(t, "grow", "{}")
				wait(t, v.changed, "the news")
				if tools := v.Tools(); tools[len(tools)-1].Name != "extra_1" {
					t.Errorf("the last tool is %q", tools[len(tools)-1].Name)
				}
			})
		}
	}
}

func TestChangeWithoutAWord(t *testing.T) {
	v := connect(t, asJSON, mcptest.Script{Era: "new"}) // which says that its list may be kept for an hour
	v.call(t, "grow", `{"quiet": true}`)
	if err := v.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if tools := v.Tools(); tools[len(tools)-1].Name != "extra_1" {
		t.Errorf("the last tool is %q", tools[len(tools)-1].Name)
	}
}

func TestServerThatAlwaysHasNews(t *testing.T) {
	v := connect(t, program, mcptest.Script{Restive: true})
	v.journal.Wait(t, "tools/list", 4)
	if len(v.changed) > 0 {
		t.Error("the same tools were told as news")
	}
}

func TestResults(t *testing.T) {
	v := connect(t, program, mcptest.Script{Era: "new"})
	want := Result{
		Text: "a loaf\nrecipe: file:///recipe.txt (how it is made)\nnote:1:\nmore salt",
		Files: []File{
			{"image/png", mcptest.Pixel, ""}, {"audio/wav", []byte("crunch"), ""}, {"application/pdf", []byte("%PDF"), "garden://plan.pdf"},
		},
	}
	if r := v.call(t, "pictures", "{}"); !reflect.DeepEqual(r, want) {
		t.Errorf("pictures: %+v", r)
	}
	for tool, want := range map[string]Result{
		"data":   {Text: `{"kind":"<rye>","loaves":9007199254740993}`},
		"fail":   {Text: "the oven is cold", Failed: true},
		"refuse": {Text: "loaves has to be a number", Failed: true, BadArguments: true},
		"ask":    {Text: "The server wants to ask the user something first, and that is not possible here.", Failed: true},
	} {
		if r := v.call(t, tool, "{}"); !reflect.DeepEqual(r, want) {
			t.Errorf("%s: %+v", tool, r)
		}
		if n := v.journal.Count("call " + tool); n != 1 {
			t.Errorf("%s came %d times", tool, n)
		}
	}
}

// What a server gives as data comes too, unless the text says the same.
func TestStructuredContent(t *testing.T) {
	const rows = `{"rows":["tulip",9007199254740993]}`
	for _, c := range []struct {
		data  string
		texts []string
		want  string
	}{
		{rows, []string{"Found 2 rows."}, "Found 2 rows.\n" + rows},
		{rows, []string{`{ "rows": ["tulip", 9007199254740993] }`}, `{ "rows": ["tulip", 9007199254740993] }`},
		{rows, []string{"Found:", rows}, "Found:\n" + rows},
		{`{"rows":2}`, []string{`{"rows":2} or so`}, `{"rows":2} or so` + "\n" + `{"rows":2}`},
		{`{"result":"a loaf"}`, []string{"a loaf"}, "a loaf"},
		{`{"result":"a\nb"}`, []string{"a", "b"}, "a\nb"},
		{`{"result":3}`, []string{"3"}, "3"},
		{`{"result":["a",{"b":1}]}`, []string{"a", `{"b": 1}`}, "a\n{\"b\": 1}"},
		{`{"result":["a","c"]}`, []string{"a", "b"}, "a\nb\n" + `{"result":["a","c"]}`},
		{`{"result":"a loaf","weight":2}`, []string{"a loaf"}, "a loaf\n" + `{"result":"a loaf","weight":2}`},
		{`{"result":{"result":"a loaf"}}`, []string{"a loaf"}, "a loaf\n" + `{"result":{"result":"a loaf"}}`}, // nobody wraps twice
		{`{}`, []string{"done"}, "done"},
		{rows, []string{" "}, rows},
	} {
		var content []map[string]string
		for _, text := range c.texts {
			content = append(content, map[string]string{"type": "text", "text": text})
		}
		raw, err := json.Marshal(map[string]any{"content": content, "structuredContent": json.RawMessage(c.data)})
		if err != nil {
			t.Fatal(err)
		}
		var answer sdk.CallToolResult
		if err := json.Unmarshal(raw, &answer); err != nil {
			t.Fatal(err)
		}
		if got := resultOf(&answer).Text; got != c.want {
			t.Errorf("%s beside %q gives\n%s", c.data, c.texts, got)
		}
	}
}

// A tool that fails may name the key it was refused with. What a tool gives that
// worked is never changed.
func TestSecretsInAnswers(t *testing.T) {
	config, v := configOf(t, program, mcptest.Script{})
	config.Secrets = []string{"oven is"}
	open(t, config, v)
	if r := v.call(t, "fail", "{}"); !r.Failed || !strings.HasPrefix(r.Text, "the ") || strings.Contains(r.Text, "oven") {
		t.Errorf("a failure: %+v", r)
	}
	if r := v.call(t, "echo", `{"text": "the oven is hot"}`); r.Text != "the oven is hot" {
		t.Errorf("a result: %+v", r)
	}
}

func TestSecretsBesideTheText(t *testing.T) {
	const secret = `rye"and\oat"`
	r := resultOf(&sdk.CallToolResult{
		IsError:           true,
		StructuredContent: map[string]any{"key": secret},
		Content: []sdk.Content{
			&sdk.TextContent{Text: "refused: " + secret},
			&sdk.EmbeddedResource{Resource: &sdk.ResourceContents{URI: "garden://" + secret + "/plan", MIMEType: "text/" + secret, Blob: []byte("%PDF")}},
		},
	})
	r.clean(newBlank(Config{Secrets: []string{secret}}))
	if want := "refused: ***\n" + `{"key":"***"}`; r.Text != want {
		t.Errorf("the text is %s", r.Text)
	}
	if f := r.Files[0]; f.URI != "garden://***/plan" || f.Type != "text/***" {
		t.Errorf("the file is %+v", f)
	}
}

func TestSignsOfLife(t *testing.T) {
	for _, w := range []way{program, events} {
		v := connect(t, w, mcptest.Script{})
		signs := make(chan struct{}, 10)
		ctx, cancel := context.WithCancel(t.Context())
		go func() {
			defer cancel()
			for range 3 {
				wait(t, signs, "a sign of life")
			}
		}()
		r, err := v.Call(ctx, "wait", json.RawMessage(`{"signs": 3}`), func() {
			signs <- struct{}{}
			panic("in the caller's code")
		})
		if e := failure(t, r, err); !errors.Is(e, context.Canceled) {
			t.Errorf("%s: %+v", w, e)
		}
		if r := v.call(t, "slow", `{"signs": 3}`); r.Text != "done at last" {
			t.Errorf("%s: %+v", w, r)
		}
	}
}

var errEnough = errors.New("enough")

func TestCallGivenUp(t *testing.T) {
	for _, w := range ways {
		t.Run(string(w), func(t *testing.T) {
			v := connect(t, w, mcptest.Script{})
			ctx, cancel := context.WithCancelCause(t.Context())
			go func() {
				v.journal.Wait(t, "call wait", 1)
				cancel(errEnough)
			}()
			if e := v.fails(ctx, t, "wait"); e.NotRun || !errors.Is(e, errEnough) {
				t.Errorf("given up: %+v", e)
			}
			v.journal.Wait(t, "cancelled wait", 1)
			// It still answers, so it keeps what it has.
			if r := v.call(t, "count", "{}"); r.Text != "2" {
				t.Errorf("count: %+v", r)
			}
			if n := v.journal.Count("tools/list"); n != 2 {
				t.Errorf("it was asked for its list %d times", n)
			}
		})
	}
}

func TestCallNeverBegun(t *testing.T) {
	v := connect(t, program, mcptest.Script{})
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(errEnough)
	if e := v.fails(ctx, t, "echo"); !e.NotRun || !errors.Is(e, errEnough) {
		t.Errorf("called off before: %+v", e)
	}
	if n := v.journal.Count("call echo"); n != 0 {
		t.Errorf("it came %d times", n)
	}
}

func TestServerThatHangs(t *testing.T) {
	set(t, &checkLimit, 100*time.Millisecond)
	for _, w := range ways {
		t.Run(string(w), func(t *testing.T) {
			v := connect(t, w, mcptest.Script{})
			ctx, cancel := context.WithCancel(t.Context())
			go func() {
				v.journal.Wait(t, "call hang", 1)
				cancel()
			}()
			if e := v.fails(ctx, t, "hang"); e.NotRun {
				t.Errorf("given up: %+v", e)
			}
			if e := v.fails(t.Context(), t, "echo"); !e.NotRun || e.Text != errHangs.Error() {
				t.Errorf("the next one: %+v", e)
			}
			wait(t, v.Done(), "the end")
			wait(t, v.ended, "the end of all")
			if n := v.journal.Count("call echo"); n != 0 {
				t.Errorf("it came %d times", n)
			}
		})
	}
}

func TestServerThatDies(t *testing.T) {
	for _, w := range ways {
		t.Run(string(w), func(t *testing.T) {
			v := connect(t, w, mcptest.Script{})
			e := v.fails(t.Context(), t, "die")
			if e.NotRun {
				t.Errorf("it is not known what it did: %+v", e)
			}
			if n := v.journal.Count("call die"); n != 1 {
				t.Errorf("it came %d times", n)
			}
			if w != program {
				if !strings.HasPrefix(e.Text, "the connection broke off: ") {
					t.Errorf("said: %s", e.Text)
				}
				// Only the request broke off.
				if r := v.call(t, "count", "{}"); r.Text != "2" {
					t.Errorf("count: %+v", r)
				}
				return
			}
			if e.Text != "it ended with exit code 3. It last wrote: the oven is on fire" {
				t.Errorf("said: %s", e.Text)
			}
			wait(t, v.Done(), "the end")
			if e := v.fails(t.Context(), t, "echo"); !e.NotRun {
				t.Errorf("the next one: %+v", e)
			}
		})
	}
}

func TestRubbish(t *testing.T) {
	v := connect(t, program, mcptest.Script{Rubbish: "Installing...\n{\"id\": 1}\n"})
	if r := v.call(t, "rubbish", "{}"); r.Text != "clean" {
		t.Errorf("result: %+v", r)
	}
}

func TestFlood(t *testing.T) {
	for _, w := range ways {
		t.Run(string(w), func(t *testing.T) {
			v := connect(t, w, mcptest.Script{})
			if e := v.fails(t.Context(), t, "flood"); e.NotRun || !strings.Contains(e.Text, "more than 16 MiB") {
				t.Errorf("failed: %+v", e)
			}
		})
	}
}

func TestCloseTakesAllWithIt(t *testing.T) {
	v := connect(t, program, mcptest.Script{})
	child, err := strconv.Atoi(v.call(t, "child", "{}").Text)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.Kill(child, 0); err != nil {
		t.Fatal("the child never ran:", err)
	}
	failed := make(chan error, 1)
	go func() {
		_, err := v.Call(context.Background(), "wait", nil, nil)
		failed <- err
	}()
	v.journal.Wait(t, "call wait", 1)
	v.Close()
	if e := failure(t, nil, <-failed); e.NotRun {
		t.Errorf("the call that went on: %+v", e)
	}
	v.journal.Wait(t, "no more input", 1)
	// It was no child of this process, so whoever inherits it takes it away.
	for range 1000 {
		if err = unix.Kill(child, 0); err != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !errors.Is(err, unix.ESRCH) {
		t.Error("its child lives on:", err)
	}
	v.Close()
}

func TestConnectionOutlivesTheStart(t *testing.T) {
	for _, w := range ways {
		t.Run(string(w), func(t *testing.T) {
			config, v := configOf(t, w, mcptest.Script{})
			start, cancel := context.WithCancelCause(t.Context())
			c, err := Connect(start, config)
			cancel(errEnough)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			v.Client = c
			v.call(t, "echo", "{}")
			call, stop := c.during(t.Context())
			defer stop()
			c.End()
			wait(t, call.Done(), "the end of the call")
			if !errors.Is(context.Cause(call), errClosed) || !errors.Is(c.Ready(t.Context()), errClosed) {
				t.Fatal("the end of the connection lost its cause")
			}
		})
	}
}
