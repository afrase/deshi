package messages

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/api"
	store "github.com/afrase/deshi/internal/connect"
	"github.com/afrase/deshi/internal/log"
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
	return New(api.Connection{URL: web.URL, Root: "/v1", Key: "warm-key", KeyForm: store.KeyHeader, HTTP: client})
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

func TestReply(t *testing.T) {
	r := bareRequest()
	r.Adaptive = true
	s := fake.New(fake.Reply{
		fake.Thinking("Rye or oat?"), fake.Redacted{}, fake.Text("Let me look."),
		fake.Command{Command: "ls <a> & b", Wait: 7}, fake.Call{Tool: "mcp", Arguments: `{"server": "oven"`}, fake.Call{Tool: "Bäcker.1 " + strings.Repeat("x", 90)},
	})
	reply, err := ask(t, connect(t, s), r)
	if err != nil {
		t.Fatal(err)
	}
	if reply.Text != "Let me look." || reply.Thinking != "Rye or oat?" || reply.Stop != log.StopToolUse {
		t.Errorf("got %+v", reply)
	}
	want := []log.Call{
		{ID: "toolu_01", Tool: "bash", Input: json.RawMessage(`{"command":"ls \u003ca\u003e \u0026 b","wait":7}`)},
		{ID: "toolu_02", Tool: "mcp", Input: json.RawMessage(`{"server": "oven"`)},
		{ID: "toolu_03", Tool: "B_cker_1_" + strings.Repeat("x", 55), Input: json.RawMessage(`{}`)},
	}
	if !reflect.DeepEqual(reply.Calls, want) {
		t.Errorf("calls %+v", reply.Calls)
	}
	if !strings.Contains(string(reply.Raw), `"name":"B_cker_1_`+strings.Repeat("x", 55)+`"`) {
		t.Errorf("the odd name goes back in %s", reply.Raw)
	}
	if reply.Usage == nil || reply.Usage.Input == 0 || reply.Usage.Output == 0 {
		t.Errorf("usage %+v", reply.Usage)
	}
	got := s.Requests()[0]
	if got.Path != "/v1/messages" || got.Header.Get("X-Api-Key") != "warm-key" || got.Header.Get("Anthropic-Version") != api.MessagesVersion {
		t.Errorf("sent %s %v", got.Path, got.Header)
	}
}

func TestStops(t *testing.T) {
	for stop, want := range map[fake.Stop]string{
		fake.End: log.StopEnd, fake.Length: log.StopLength, fake.Window: log.StopWindow, fake.Refusal: log.StopRefusal,
	} {
		reply, err := ask(t, connect(t, fake.New(fake.Reply{fake.Text("Bread"), stop})), bareRequest())
		if err != nil || reply.Stop != want {
			t.Errorf("%s: got %q, %v", stop, reply.Stop, err)
		}
	}
	stopped := func(reason string) string { return `{"type":"message_delta","delta":{"stop_reason":"` + reason + `"}}` }
	const (
		call  = `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t1","name":"bash","input":{"command":"ls"}}}`
		ended = `{"type":"content_block_stop","index":0}`
	)
	for _, c := range []struct {
		events []string
		stop   string
		calls  int
		half   bool
	}{
		{[]string{stopped("stop_sequence")}, log.StopEnd, 0, false},
		{[]string{stopped("a_new_one")}, log.StopEnd, 0, false},
		{[]string{call, ended, stopped("end_turn")}, log.StopToolUse, 1, false},
		{[]string{call, ended, stopped("max_tokens")}, log.StopLength, 1, false},
		{[]string{call, stopped("tool_use")}, log.StopEnd, 0, true}, // the call never ended
		{[]string{call, stopped("max_tokens")}, log.StopLength, 0, true},
	} {
		reply, err := ask(t, connect(t, fake.New(canned(c.events...))), bareRequest())
		if err != nil || reply.Stop != c.stop || len(reply.Calls) != c.calls || reply.Half != c.half {
			t.Errorf("%q: got %+v, %v", c.events, reply, err)
		}
	}
}

// What this code doesn't know goes back as it came, and in its place.
func TestRawBlocks(t *testing.T) {
	s := fake.New(canned(
		`{"type":"message_start","message":{"usage":{"input_tokens":5,"cache_read_input_tokens":90,"cache_creation_input_tokens":3,"cache_creation":{"ephemeral_5m_input_tokens":1,"ephemeral_1h_input_tokens":2},"output_tokens":1}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":"","new":{"b":1,"a":2}}}`,
		`{"type":"ping"}`,
		`{"type":"from_later","index":0,"delta":[1]}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"","estimated_tokens":50}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"ab"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"c/+=="}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":"Fir"}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"st <b>\u2028\n"}}`,
		`{"type":"content_block_stop","index":1}`,
		`{"type":"content_block_start","index":2,"content_block":{"type":"later_block","data": [1.0, 2]}}`,
		`{"type":"content_block_stop","index":2}`,
		`{"type":"content_block_start","index":3,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_stop","index":3}`,
		`{"type":"content_block_start","index":4,"content_block":{"type":"tool_use","id":"t1","name":"bash","input":{},"caller":{"type":"direct"}}}`,
		`{"type":"content_block_delta","index":4,"delta":{"type":"input_json_delta","partial_json":"{\"wait\": 5, \"comm"}}`,
		`{"type":"content_block_delta","index":4,"delta":{"type":"input_json_delta","partial_json":"and\": \"ls\"}"}}`,
		`{"type":"content_block_stop","index":4}`,
		`{"type":"message_delta","delta":{"stop_reason":null},"usage":{"output_tokens":20}}`,
		`{"type":"content_block_start","index":5,"content_block":{"type":"text","text":"Second"}}`,
		`{"type":"content_block_stop","index":5}`,
		`{"type":"content_block_start","index":6,"content_block":{"type":"thinking","thinking":"never signed","signature":""}}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":44,"output_tokens_details":{"thinking_tokens":30}}}`,
		// The connection ends without message_stop, which is no loss now.
	))
	reply, err := ask(t, connect(t, s), bareRequest())
	if err != nil {
		t.Fatal(err)
	}
	want := log.Reply{
		Stop: log.StopToolUse, Text: "First <b>\u2028\n\n\nSecond", Thinking: "never signed",
		Calls: []log.Call{{ID: "t1", Tool: "bash", Input: json.RawMessage(`{"wait": 5, "command": "ls"}`)}},
		Usage: &log.Usage{Input: 5, CacheRead: 90, CacheWrite: 3, CacheWriteHour: 2, Output: 44, Thinking: 30},
		Raw: json.RawMessage(`[{"type":"thinking","thinking":"","signature":"abc/+==","new":{"b":1,"a":2}},` +
			`{"type":"text","text":"First <b>\u2028\n"},{"type":"later_block","data":[1.0,2]},` +
			`{"type":"tool_use","id":"t1","name":"bash","input":{"wait":5,"command":"ls"},"caller":{"type":"direct"}},` +
			`{"type":"text","text":"Second"}]`),
	}
	if !reflect.DeepEqual(reply, want) {
		t.Errorf("got  %+v\n%s\nwant %+v\n%s", reply, reply.Raw, want, want.Raw)
	}
}

// Each call would be run, so one that comes twice is one. A reply that
// contradicts itself is none.
func TestRepeatedBlocks(t *testing.T) {
	begin := func(place, block string) string {
		return `{"type":"content_block_start","index":` + place + `,"content_block":` + block + `}`
	}
	stop := func(place string) string { return `{"type":"content_block_stop","index":` + place + `}` }
	const (
		ls    = `{"type":"tool_use","id":"t1","name":"bash","input":{"command":"ls"}}`
		pwd   = `{"type":"tool_use","id":"t1","name":"bash","input":{"command":"pwd"}}`
		read  = `{"type":"tool_use","id":"t1","name":"read","input":{"command":"ls"}}`
		other = `{"type":"tool_use","id":"t2","name":"bash","input":{"command":"ls"}}`
		none  = `{"type":"tool_use","id":"","name":"bash","input":{"command":"ls"}}`
		empty = `{"type":"tool_use","id":"t1","name":"bash","input":{}}`
		text  = `{"type":"text","text":"Rye"}`
		hm    = `{"type":"thinking","thinking":"Hm","signature":"s"}`
		piece = `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"command\":\"ls\"}"}}`
	)
	for name, c := range map[string]struct {
		events []string
		calls  int // 0: the reply is broken
	}{
		"in the same place":         {[]string{begin("0", ls), stop("0"), begin("0", ls), stop("0")}, 1},
		"in another place":          {[]string{begin("0", ls), stop("0"), begin("1", ls), stop("1")}, 1},
		"in pieces":                 {[]string{begin("0", empty), piece, stop("0"), begin("0", empty), piece, stop("0")}, 1},
		"without an id":             {[]string{begin("0", none), stop("0"), begin("1", none), stop("1")}, 2},
		"with another id":           {[]string{begin("0", ls), stop("0"), begin("1", other), stop("1")}, 2},
		"an id on another command":  {[]string{begin("0", ls), stop("0"), begin("1", pwd), stop("1")}, 0},
		"an id on another tool":     {[]string{begin("0", ls), stop("0"), begin("1", read), stop("1")}, 0},
		"a place with another call": {[]string{begin("0", ls), stop("0"), begin("0", other), stop("0")}, 2},
		"nothing is counted":        {[]string{begin("0", hm), stop("0"), begin("0", text), stop("0"), begin("0", ls), stop("0"), begin("0", text), stop("0"), begin("0", other), stop("0")}, 2},
		"a place with no id":        {[]string{begin("0", none), stop("0"), begin("0", none), stop("0")}, 0},
		"a call that is still open": {[]string{begin("0", ls), begin("0", ls), stop("0")}, 0},
		"a text after a call":       {[]string{begin("0", ls), stop("0"), begin("0", text), stop("0")}, 1},
		"a text":                    {[]string{begin("0", text), stop("0"), begin("0", text), stop("0"), begin("1", ls), stop("1")}, 0},
		"a call after an open text": {[]string{begin("0", text), begin("0", ls), stop("0")}, 0},
		"a text that is still open": {[]string{begin("0", text), begin("0", text), stop("0"), begin("1", ls), stop("1")}, 0},
		"a thought":                 {[]string{begin("0", hm), stop("0"), begin("0", hm), stop("0"), begin("1", ls), stop("1")}, 0},
	} {
		events := slices.Concat(c.events, []string{`{"type":"message_delta","delta":{"stop_reason":"tool_use"}}`})
		reply, err := ask(t, connect(t, fake.New(canned(events...))), bareRequest())
		if c.calls == 0 {
			if e, ok := errors.AsType[*api.Error](err); !ok || e.Kind != api.Broken || reply.Calls != nil || reply.Raw != nil {
				t.Errorf("%s: got %+v, %v", name, reply, err)
			}
			continue
		}
		if err != nil || len(reply.Calls) != c.calls || strings.Count(string(reply.Raw), `"tool_use"`) != c.calls {
			t.Errorf("%s: got %+v, %s, %v", name, reply, reply.Raw, err)
		}
	}
}

func TestStreamFails(t *testing.T) {
	const begin = `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"Half"}}`
	for _, c := range []struct {
		step fake.Step
		kind api.Kind
		text string
	}{
		{fake.HTTPError{Status: 529, Body: `{"error":{"type":"overloaded_error","message":"Busy"}}`}, api.Overloaded, ""},
		{fake.Reply{fake.Text("Half"), fake.Break{}}, api.Broken, "Half"},
		{fake.Reply{fake.Text("Half"), fake.StreamError{Type: "overloaded_error", Message: "Busy"}}, api.Overloaded, "Half"},
		{fake.Reply{fake.Text("Half"), fake.StreamError{Type: "capacity_exceeded", Message: "Full"}}, api.Overloaded, "Half"},
		{fake.Reply{fake.Text("Half"), fake.StreamError{Type: "brand_new_error", Message: "Odd"}}, api.Broken, "Half"},
		{canned(begin), api.Broken, "Half"},
		{canned(begin, `{"type":"message_stop"}`), api.Broken, "Half"},
		{canned(begin, `half`), api.Broken, "Half"},
		{canned(begin, `{"type":"content_block_delta","index":"0"}`), api.Broken, "Half"},
		{canned(begin, `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"x"}}`), api.Broken, "Half"},
		{canned(begin, `{"type":"content_block_start","index":1,"content_block":[]}`), api.Broken, "Half"},
	} {
		s := fake.New(c.step)
		reply, err := ask(t, connect(t, s), bareRequest())
		e, ok := errors.AsType[*api.Error](err)
		if !ok || e.Kind != c.kind || e.Message == "" || reply.Text != c.text || reply.Raw != nil || reply.Stop != "" {
			t.Errorf("%+v\ngot %+v, %v", c.step, reply, err)
		}
	}
}

// A broken reply keeps the thinking that was finished and what it cost, but
// no call.
func TestWhatIsKeptOfABrokenReply(t *testing.T) {
	r := bareRequest()
	r.Adaptive = true
	s := fake.New(fake.Reply{
		fake.Thinking("Rye?"), fake.Text("I will"), fake.Command{Command: "ls"}, fake.Text(" look"), fake.Thinking("Oat"), fake.Break{},
	})
	reply, err := ask(t, connect(t, s), r)
	if err == nil || reply.Text != "I will\n\n look" || reply.Thinking != "Rye?" || reply.Calls != nil || reply.Usage == nil {
		t.Errorf("got %+v, %v", reply, err)
	}
}

func TestStopInTheMiddle(t *testing.T) {
	never := make(chan struct{})
	s := fake.New(fake.Reply{fake.Text("Half"), fake.Silence(never), fake.Text("whole")})
	a := connect(t, s)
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
	if !errors.Is(err, context.Canceled) || reply.Text != "Half" || reply.Usage == nil {
		t.Errorf("got %+v, %v", reply, err)
	}
}
