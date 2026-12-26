package completions

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// connect gives an adapter for the server. Nothing but what a test expects
// may break the API's rules.
func connect(t *testing.T, s *fake.Server) *Adapter {
	t.Helper()
	web := httptest.NewServer(s)
	client := api.NewClient()
	t.Cleanup(func() {
		web.Close()
		client.CloseIdleConnections()
		if v := s.Violations(); v != nil {
			t.Errorf("violations: %q", v)
		}
	})
	return New(api.Connection{URL: web.URL, Root: "/v1", Key: "warm-key", HTTP: client})
}

// ask sends a request and checks that what came live is what the reply says.
func ask(t *testing.T, a *Adapter, r api.Request) (log.Reply, error) {
	t.Helper()
	body, err := a.Build(r)
	if err != nil {
		t.Fatal(err)
	}
	var live api.Delta
	reply, err := a.Stream(t.Context(), body, func(d api.Delta) {
		live.Text += d.Text
		live.Thinking += d.Thinking
	})
	if live.Text != reply.Text || err == nil && live.Thinking != reply.Thinking {
		t.Errorf("live %+v is not the reply's %q, %q", live, reply.Text, reply.Thinking)
	}
	return reply, err
}

// canned is a stream written out, for what the fake server doesn't do.
func canned(events ...string) fake.HTTPError {
	var b strings.Builder
	for _, e := range events {
		b.WriteString("data: " + e + "\n\n")
	}
	return fake.HTTPError{Status: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: b.String()}
}

const end = "[DONE]"

func piece(delta string) string { return `{"choices":[{"index":0,"delta":` + delta + `}]}` }

func over(reason string) string {
	return `{"choices":[{"index":0,"delta":{},"finish_reason":"` + reason + `"}]}`
}

func TestReply(t *testing.T) {
	s := fake.New(fake.Reply{
		fake.Thinking("Rye or oat?"), fake.Redacted{}, fake.Text("Let me look."), fake.Text("Now."),
		fake.Command{Command: "ls <a> & b", Wait: 7}, fake.Call{Tool: "mcp", Arguments: `{"server": "oven"`}, fake.Call{Tool: "Bäcker.1 " + strings.Repeat("x", 90)},
	})
	reply, err := ask(t, connect(t, s), bareRequest())
	if err != nil {
		t.Fatal(err)
	}
	if reply.Text != "Let me look.\n\nNow." || reply.Thinking != "Rye or oat?" || reply.Stop != log.StopToolUse || reply.Half {
		t.Errorf("got %+v", reply)
	}
	want := []log.Call{
		{ID: "call_01", Tool: "bash", Input: json.RawMessage(`{"command":"ls \u003ca\u003e \u0026 b","wait":7}`)},
		{ID: "call_02", Tool: "mcp", Input: json.RawMessage(`{"server": "oven"`)},
		{ID: "call_03", Tool: "B_cker_1_" + strings.Repeat("x", 55), Input: json.RawMessage(`{}`)},
	}
	if !reflect.DeepEqual(reply.Calls, want) {
		t.Errorf("calls %+v", reply.Calls)
	}
	raw := string(reply.Raw)
	if !strings.Contains(raw, `"name":"B_cker_1_`+strings.Repeat("x", 55)+`"`) || strings.Count(raw, `"arguments":"{}"`) != 2 ||
		!strings.Contains(raw, `"reasoning_content":"Rye or oat?"`) || strings.Count(raw, `"type":"reasoning.`) != 2 {
		t.Errorf("it goes back as %s", raw)
	}
	if u := reply.Usage; u == nil || u.Input == 0 || u.Output == 0 || u.Thinking == 0 {
		t.Errorf("usage %+v", reply.Usage)
	}
	got := s.Requests()[0]
	if got.Path != "/v1/chat/completions" || got.Header.Get("Authorization") != "Bearer warm-key" {
		t.Errorf("sent %s %v", got.Path, got.Header)
	}
}

// goesOn puts a reply and its results at the end of a request, as a chat would.
func goesOn(r api.Request, reply log.Reply, change func(*view.Reply), parts ...view.Part) api.Request {
	back := view.Reply{Raw: reply.Raw, Text: reply.Text}
	next := view.Message{Parts: parts}
	for _, c := range reply.Calls {
		back.Calls = append(back.Calls, view.Call{ID: c.ID, Tool: c.Tool, Input: c.Input})
		next.Results = append(next.Results, view.Result{ID: c.ID, Text: "[done]"})
	}
	if change != nil {
		change(&back)
	}
	r.Chat.Messages = append(r.Chat.Messages, view.Message{Reply: &back}, next)
	return r
}

// The server checks that a reply comes back as it was, with all that it signed.
func TestRepliesGoBack(t *testing.T) {
	picture := view.Part{Image: &log.Image{File: "img/a.png", Type: "image/png"}, Result: "call_01"}
	yes := fake.Reply{fake.Thinking("Hm, rye it is"), fake.Text("Yes"), fake.Command{Command: "ls"}}
	for name, c := range map[string]struct {
		reply    fake.Reply
		change   func(*view.Reply)
		parts    []view.Part
		thoughts string // the fields for the thinking that came back
	}{
		"all of it":                  {yes, nil, []view.Part{picture}, "reasoning_content reasoning_details"},
		"without what was tied":      {yes, func(r *view.Reply) { r.NoReasoning = true }, nil, "reasoning_content"},
		"without all it has thought": {yes, func(r *view.Reply) { r.NoReasoning, r.Forget = true, true }, nil, ""},
		"without its own form":       {yes, func(r *view.Reply) { r.Raw = nil }, nil, ""},
		"thinking in pieces": {
			fake.Reply{fake.Thinking("Hm"), fake.Redacted{}, fake.Thinking("So"), fake.Command{Command: "ls"}, fake.Thinking("Oh"), fake.Command{Command: "ls"}},
			nil, nil, "reasoning_content reasoning_details",
		},
		"cut inside a call":      {fake.Reply{fake.Text("Yes"), fake.Arguments(`{"comm`), fake.Length}, nil, []view.Part{{Text: "Go on"}}, ""},
		"a call that is no JSON": {fake.Reply{fake.Arguments(`["ls"]`), fake.Arguments("ls"), fake.Arguments("")}, nil, nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			s := fake.New(c.reply, fake.Reply{fake.Text("Done")})
			a := connect(t, s)
			first := bareRequest()
			first.Image = loadImage
			reply, err := ask(t, a, first)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ask(t, a, goesOn(first, reply, c.change, c.parts...)); err != nil {
				t.Error(err)
			}
			var thoughts []string
			for _, field := range []string{"reasoning_content", "reasoning_details"} {
				if strings.Contains(string(s.Requests()[1].Body), `"`+field+`"`) {
					thoughts = append(thoughts, field)
				}
			}
			if got := strings.Join(thoughts, " "); got != c.thoughts {
				t.Errorf("the server got back %q", got)
			}
		})
	}
}

func TestTheServerTakesARequestWithAll(t *testing.T) {
	s := fake.New(fake.Reply{fake.Text("Yes")})
	s.SetModels(fake.Model{ID: "baker-1", Output: 64_000, Efforts: []string{"high"}})
	r := fullRequest()
	r.NoCalls = true
	r.Chat.Messages = append(r.Chat.Messages[:1], r.Chat.Messages[7:]...) // the server never sent those between
	if _, err := ask(t, connect(t, s), r); err != nil {
		t.Error(err)
	}
}

// Each server has its own idea of how a call comes in pieces.
func TestCalls(t *testing.T) {
	const args = `"arguments":"{\"command\":\"ls\"}"`
	one := func(place, id, function string) string {
		return `{` + place + `"id":"` + id + `","type":"function","function":{` + function + `}}`
	}
	calls := func(all ...string) string { return piece(`{"tool_calls":[` + strings.Join(all, ",") + `]}`) }
	const first, second = `"index":0,`, `"index":1,`
	for name, c := range map[string]struct {
		events []string
		ids    string // our own are written as *
		stop   string
		half   bool
	}{
		"whole":                        {[]string{calls(one(first, "a", `"name":"bash",`+args)), over("tool_calls"), end}, "a", log.StopToolUse, false},
		"the reason is another":        {[]string{calls(one(first, "a", `"name":"bash",`+args)), over("stop"), end}, "a", log.StopToolUse, false},
		"in pieces":                    {[]string{calls(one(first, "a", `"name":"bash","arguments":"{\"command\""`)), calls(`{"index":0,"function":{"arguments":":\"ls\"}"}}`), over("stop"), end}, "a", log.StopToolUse, false},
		"with id and name each time":   {[]string{calls(one(first, "a", `"name":"bash","arguments":"{\"command\""`)), calls(one(first, "a", `"name":"bash","arguments":":\"ls\"}"`)), over("stop"), end}, "a", log.StopToolUse, false},
		"one inside another":           {[]string{calls(one(first, "a", `"name":"bash"`), one(second, "b", `"name":"bash"`)), calls(`{"index":0,"function":{`+args+`}}`, `{"index":1,"function":{`+args+`}}`), over("stop"), end}, "a b", log.StopToolUse, false},
		"without a number":             {[]string{calls(one("", "a", `"name":"bash"`)), calls(`{"function":{` + args + `}}`), calls(one("", "b", `"name":"bash",`+args)), over("stop"), end}, "a b", log.StopToolUse, false},
		"all with the same number":     {[]string{calls(one(first, "a", `"name":"bash",`+args)), calls(one(first, "b", `"name":"bash",`+args)), over("stop"), end}, "a b", log.StopToolUse, false},
		"without an id":                {[]string{calls(one(first, "", `"name":"bash",`+args), one(second, "", `"name":"bash",`+args)), over("stop"), end}, "* *", log.StopToolUse, false},
		"without either":               {[]string{calls(one("", "", `"name":"bash",`+args), one("", "", `"name":"bash",`+args)), over("stop"), end}, "* *", log.StopToolUse, false},
		"one that is sent twice":       {[]string{calls(one(first, "a", `"name":"bash",`+args), one(second, "a", `"name":"bash",`+args)), over("stop"), end}, "a", log.StopToolUse, false},
		"twice with the same number":   {[]string{calls(one(first, "a", `"name":"bash",`+args)), calls(one(first, "a", `"name":"bash",`+args)), over("stop"), end}, "a", log.StopToolUse, false},
		"twice without a number":       {[]string{calls(one("", "a", `"name":"bash",`+args)), calls(one("", "a", `"name":"bash",`+args)), over("stop"), end}, "a", log.StopToolUse, false},
		"an object":                    {[]string{calls(one(first, "a", `"name":"bash","arguments":{"command":"ls"}`)), over("stop"), end}, "a", log.StopToolUse, false},
		"cut after it":                 {[]string{calls(one(first, "a", `"name":"bash",`+args)), over("length"), end}, "a", log.StopLength, false},
		"cut inside the second":        {[]string{calls(one(first, "a", `"name":"bash",`+args), one(second, "b", `"name":"bash","arguments":"{\"comm"`)), over("length"), end}, "a", log.StopLength, true},
		"cut, in another word":         {[]string{calls(one(first, "a", `"name":"bash",`+args), one(second, "b", `"name":"bash","arguments":"{\"comm"`)), over("model_length"), end}, "a", log.StopLength, true},
		"cut before its arguments":     {[]string{calls(one(first, "a", `"name":"bash","arguments":""`)), over("length"), end}, "", log.StopLength, true},
		"the server just stops":        {[]string{calls(one(first, "a", `"name":"bash",`+args)), over("stop")}, "a", log.StopToolUse, false},
		"nothing at all":               {[]string{over("stop"), end}, "", log.StopEnd, false},
		"it refuses":                   {[]string{piece(`{"refusal":"No."}`), over("stop"), end}, "", log.StopRefusal, false},
		"a filter ends it":             {[]string{piece(`{"content":"Rye"}`), over("content_filter"), end}, "", log.StopRefusal, false},
		"an unknown reason":            {[]string{piece(`{"content":"Rye"}`), over("eos"), end}, "", log.StopEnd, false},
		"more than what was asked for": {[]string{`{"choices":[{"delta":{"content":"Rye"}},{"delta":{"content":"Oat"}}]}`, over("stop"), end}, "", log.StopEnd, false},
	} {
		t.Run(name, func(t *testing.T) {
			reply, err := ask(t, connect(t, fake.New(canned(c.events...))), bareRequest())
			if err != nil || reply.Stop != c.stop || reply.Half != c.half {
				t.Errorf("got %+v, %v", reply, err)
			}
			var back struct {
				Calls []struct {
					ID       string
					Function struct{ Name, Arguments string }
				} `json:"tool_calls"`
			}
			if err := json.Unmarshal(reply.Raw, &back); err != nil || len(back.Calls) != len(reply.Calls) {
				t.Fatalf("%s goes back, %v", reply.Raw, err)
			}
			var ids []string
			for i, call := range reply.Calls {
				if b := back.Calls[i]; call.Tool != "bash" || string(call.Input) != `{"command":"ls"}` || b.ID != call.ID || b.Function.Name != "bash" || b.Function.Arguments != string(call.Input) {
					t.Errorf("the call %+v goes back as %+v", call, b)
				}
				ids = append(ids, made.ReplaceAllString(call.ID, "*"))
			}
			if got := strings.Join(ids, " "); got != c.ids {
				t.Errorf("the ids are %q", got)
			}
			if strings.Contains(strings.Join(c.events, ""), "Oat") && reply.Text != "Rye" {
				t.Errorf("the text is %q", reply.Text)
			}
		})
	}
}

// Some servers give all calls of a reply one id. Then each but the first gets
// another, and one that comes again is still only one.
func TestDifferentCallsWithOneID(t *testing.T) {
	call := func(place, name, arguments string) string {
		return piece(`{"tool_calls":[{"index":` + place + `,"id":"a","function":{"name":"` + name + `","arguments":"{\"command\":\"` + arguments + `\"}"}}]}`)
	}
	reply, err := ask(t, connect(t, fake.New(canned(
		call("0", "bash", "ls"), call("1", "bash", "pwd"), call("2", "read", "ls"), call("3", "bash", "pwd"), over("stop"), end,
	))), bareRequest())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range reply.Calls {
		got = append(got, made.ReplaceAllString(c.ID, "*")+" "+c.Tool+" "+string(c.Input))
	}
	want := []string{`a bash {"command":"ls"}`, `* bash {"command":"pwd"}`, `* read {"command":"ls"}`}
	if !slices.Equal(got, want) || strings.Count(string(reply.Raw), `"id"`) != len(want) {
		t.Errorf("got %q, and back go %s", got, reply.Raw)
	}
}

var made = regexp.MustCompile(`^[0-9a-f]{9}$`)

// What this code doesn't know goes back as a whole of its pieces.
func TestUnknownFields(t *testing.T) {
	for name, c := range map[string]struct {
		deltas   []string
		thinking string
		want     string // the message without its role
	}{
		"a text": {
			[]string{`{"reasoning":"Hm, "}`, `{"reasoning":"rye","reasoning_details":[]}`, `{"content":"Yes","reasoning":null}`},
			"Hm, rye", `"content":"Yes","reasoning":"Hm, rye"`,
		},
		"the same in two": {
			[]string{
				`{"reasoning":"Hm","reasoning_details":[{"type":"reasoning.text","text":"Hm","id":"r1","format":"f","index":0,"signature":null}]}`,
				`{"reasoning":"Hm","reasoning_details":[{"type":"reasoning.text","text":"Hm","id":"r1","format":"f","index":0}]}`,
				`{"reasoning_details":[{"type":"reasoning.text","signature":"s1","index":0},{"type":"reasoning.encrypted","data":"d1","index":1}]}`,
			},
			"HmHm", `"content":null,"reasoning":"HmHm","reasoning_details":[{"format":"f","id":"r1","index":0,"signature":"s1","text":"HmHm","type":"reasoning.text"},{"data":"d1","index":1,"type":"reasoning.encrypted"}]`,
		},
		"only in a list": {
			[]string{`{"reasoning_details":[{"type":"reasoning.summary","summary":"Hm","index":0}]}`, `{"reasoning_details":[{"type":"reasoning.summary","summary":"!","index":0}]}`},
			"Hm!", `"content":null,"reasoning_details":[{"index":0,"summary":"Hm!","type":"reasoning.summary"}]`,
		},
		"blocks without a number": {
			[]string{
				`{"reasoning_content":"Hm","thinking_blocks":[{"type":"thinking","thinking":"Hm","signature":null}]}`,
				`{"reasoning_content":"!","thinking_blocks":[{"type":"thinking","thinking":"!"}]}`,
				`{"thinking_blocks":[{"type":"thinking","thinking":"","signature":"s1"}]}`,
				`{"thinking_blocks":[{"type":"redacted_thinking","data":"d1"},{"type":"redacted_thinking","data":"d2"}]}`,
				`{"thinking_blocks":[{"type":"thinking","thinking":"So","signature":"s2"}]}`,
			},
			"Hm!", `"content":null,"reasoning_content":"Hm!","thinking_blocks":[{"signature":"s1","thinking":"Hm!","type":"thinking"},{"data":"d1","type":"redacted_thinking"},{"data":"d2","type":"redacted_thinking"},{"signature":"s2","thinking":"So","type":"thinking"}]`,
		},
		"numbers that are none": {
			[]string{
				`{"reasoning_details":[{"text":"Hm","index":{}},{"text":"So","index":[1]},{"text":"Oh","index":"a"}]}`,
				`{"reasoning_details":[{"text":"!","index":{}},{"text":"?","index":[1]},{"text":".","index":"a"}]}`,
			},
			"HmSoOh!?.", `"content":null,"reasoning_details":[{"index":{},"text":"Hm!"},{"index":[1],"text":"So?"},{"index":"a","text":"Oh."}]`,
		},
		"in the content": {
			[]string{`{"content":[{"type":"thinking","thinking":[{"type":"text","text":"Hm"}]}]}`, `{"content":[{"type":"text","text":"Yes"}]}`, `{"content":"!"}`},
			"Hm", `"content":"Yes!"`,
		},
		"something else": {
			[]string{`{"later":{"n":1.0,"words":"a <b>","list":[1,"x"]},"empty":[],"nothing":null,"name":"rye"}`, `{"later":{"n":2,"words":"c","list":[2]},"name":"rye"}`},
			"", `"content":null,"later":{"list":[1,"x",2],"n":2,"words":"a <b>c"},"name":"rye"`,
		},
		"of a call": {
			[]string{`{"tool_calls":[{"index":0,"id":"a","type":"function","function":{"name":"bash","arguments":"{}"},"extra_content":{"sign":"x"}}]}`, `{"tool_calls":[{"index":0,"extra_content":{"sign":"y"}}]}`},
			"", `"content":null,"tool_calls":[{"id":"a","type":"function","function":{"name":"bash","arguments":"{}"},"extra_content":{"sign":"xy"}}]`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			var events []string
			for _, d := range c.deltas {
				events = append(events, piece(d))
			}
			reply, err := ask(t, connect(t, fake.New(canned(append(events, over("stop"), end)...))), bareRequest())
			if want := `{"role":"assistant",` + c.want + `}`; err != nil || reply.Thinking != c.thinking || string(reply.Raw) != want {
				t.Errorf("it thought %q, %v\ngot  %s\nwant %s", reply.Thinking, err, reply.Raw, want)
			}
		})
	}
}

func TestUsage(t *testing.T) {
	const used = `"usage":{"prompt_tokens":12000,"prompt_tokens_details":{"cached_tokens":4000,"cache_write_tokens":7000},"completion_tokens":44,"completion_tokens_details":{"reasoning_tokens":30},"cost":0.5}`
	want := &log.Usage{Input: 1000, CacheRead: 4000, CacheWrite: 7000, Output: 44, Thinking: 30, Cost: 0.5}
	for name, c := range map[string]struct {
		events []string
		want   *log.Usage
	}{
		"in a piece of its own":  {[]string{over("stop"), `{"choices":[],` + used + `}`, end}, want},
		"and nothing after it":   {[]string{over("stop"), `{"choices":[],` + used + `}`}, want},
		"in the last piece":      {[]string{`{"choices":[{"delta":{},"finish_reason":"stop"}],` + used + `}`, end}, want},
		"none":                   {[]string{over("stop"), end}, nil},
		"of a form of its own":   {[]string{over("stop"), `{"choices":[],"usage":{"prompt_tokens":"many"}}`, end}, nil},
		"of pieces with nothing": {[]string{`{"choices":[],"usage":null}`, over("stop"), end}, nil},
	} {
		reply, err := ask(t, connect(t, fake.New(canned(c.events...))), bareRequest())
		if err != nil || !reflect.DeepEqual(reply.Usage, c.want) {
			t.Errorf("%s: got %+v, %v", name, reply.Usage, err)
		}
	}
}

func TestStreamFails(t *testing.T) {
	word := piece(`{"content":"Half"}`)
	for _, c := range []struct {
		step fake.Step
		kind api.Kind
		text string
	}{
		{fake.HTTPError{Status: 503, Body: `{"error":{"code":null,"message":"Busy"}}`}, api.Overloaded, ""},
		{fake.Reply{fake.Text("Half"), fake.Break{}}, api.Broken, "Half"},
		{fake.Reply{fake.Text("Half"), fake.StreamError{Type: "rate_limit_exceeded", Message: "Busy"}}, api.RateLimit, "Half"},
		{canned(word, `{"choices":[{"delta":{},"finish_reason":"error"}],"error":{"code":502,"message":"Gone"}}`), api.ServerError, "Half"},
		{canned(word, `{"object":"error","code":400,"message":"too much"}`), api.Refused, "Half"},
		{canned(word, over("error")), api.Broken, "Half"},
		{canned(word, over("abort"), end), api.Broken, "Half"},
		{canned(word, over("aborted"), end), api.Broken, "Half"},
		{canned(word, piece(`{"tool_calls":[{"index":0,"id":"a","function":{"name":"bash","arguments":"{}"}}]}`), over("insufficient_system_resource"), end), api.Broken, "Half"},
		{canned(word), api.Broken, "Half"},
		{canned(word, end), api.Broken, "Half"}, // a gateway may write that behind anything
		{canned(word, `[]`), api.Broken, "Half"},
		{canned(word, `{"choices":[{"delta":"Hm"}]}`), api.Broken, "Half"},
		{canned(word, piece(`{"tool_calls":"ls"}`)), api.Broken, "Half"},
		{canned(word, piece(`{"tool_calls":[1]}`)), api.Broken, "Half"},
	} {
		reply, err := ask(t, connect(t, fake.New(c.step)), bareRequest())
		e, ok := errors.AsType[*api.Error](err)
		if !ok || e.Kind != c.kind || e.Message == "" || reply.Text != c.text || reply.Raw != nil || reply.Stop != "" {
			t.Errorf("%+v\ngot %+v, %v", c.step, reply, err)
		}
	}
}

// A broken reply keeps the thinking that was finished, but no call.
func TestWhatIsKeptOfABrokenReply(t *testing.T) {
	for name, c := range map[string]struct {
		reply          fake.Reply
		text, thinking string
	}{
		"in a call":      {fake.Reply{fake.Thinking("Rye?"), fake.Text("I look"), fake.Command{Command: "ls"}, fake.Break{}}, "I look", "Rye?"},
		"in the thought": {fake.Reply{fake.Thinking("Rye?"), fake.Break{}}, "", ""},
	} {
		reply, err := ask(t, connect(t, fake.New(c.reply)), bareRequest())
		if err == nil || reply.Text != c.text || reply.Thinking != c.thinking || reply.Calls != nil {
			t.Errorf("%s: got %+v, %v", name, reply, err)
		}
	}
}

func TestStopInTheMiddle(t *testing.T) {
	never := make(chan struct{})
	a := connect(t, fake.New(fake.Reply{fake.Text("Half"), fake.Silence(never), fake.Text("whole")}))
	body, err := a.Build(bareRequest())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var live string
	reply, err := a.Stream(ctx, body, func(d api.Delta) {
		if live += d.Text; live == "Half" {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) || reply.Text != "Half" {
		t.Errorf("got %+v, %v", reply, err)
	}
}
