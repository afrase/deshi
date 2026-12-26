package responses

import (
	"cmp"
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

func added(place, item string) string {
	return `{"type":"response.output_item.added","output_index":` + place + `,"item":` + item + `}`
}

func done(place, item string) string {
	return `{"type":"response.output_item.done","output_index":` + place + `,"item":` + item + `}`
}

func over(status, more string) string {
	return `{"type":"response.` + status + `","response":{"id":"r1","status":"` + status + `"` + more + `}}`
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
		{ID: "call_06", Tool: "bash", Input: json.RawMessage(`{"command":"ls \u003ca\u003e \u0026 b","wait":7}`)},
		{ID: "call_08", Tool: "mcp", Input: json.RawMessage(`{"server": "oven"`)},
		{ID: "call_10", Tool: "B_cker_1_" + strings.Repeat("x", 55), Input: json.RawMessage(`{}`)},
	}
	if !reflect.DeepEqual(reply.Calls, want) {
		t.Errorf("calls %+v", reply.Calls)
	}
	raw := string(reply.Raw)
	if !strings.Contains(raw, `"name":"B_cker_1_`+strings.Repeat("x", 55)+`"`) || strings.Count(raw, `"arguments":"{}"`) != 2 || strings.Count(raw, `"encrypted_content"`) != 2 {
		t.Errorf("it goes back as %s", raw)
	}
	if u := reply.Usage; u == nil || u.Input == 0 || u.Output == 0 || u.Thinking == 0 {
		t.Errorf("usage %+v", reply.Usage)
	}
	got := s.Requests()[0]
	if got.Path != "/v1/responses" || got.Header.Get("Authorization") != "Bearer warm-key" {
		t.Errorf("sent %s %v", got.Path, got.Header)
	}
}

// goesOn puts a reply and its results at the end of a request, as a chat would.
func goesOn(r api.Request, reply log.Reply, noReasoning bool, parts ...view.Part) api.Request {
	back := view.Reply{Raw: reply.Raw, Text: reply.Text, NoReasoning: noReasoning}
	next := view.Message{Parts: parts}
	for _, c := range reply.Calls {
		back.Calls = append(back.Calls, view.Call{ID: c.ID, Tool: c.Tool, Input: c.Input})
		next.Results = append(next.Results, view.Result{ID: c.ID, Text: "[done]"})
	}
	r.Chat.Messages = append(r.Chat.Messages, view.Message{Reply: &back}, next)
	return r
}

// The server checks that each item is the one it sent, and that reasoning has
// what belongs to it.
func TestRepliesGoBack(t *testing.T) {
	picture := view.Part{Image: &log.Image{File: "img/a.png", Type: "image/png"}, Result: "call_04"}
	for name, c := range map[string]struct {
		reply       fake.Reply
		noReasoning bool
		parts       []view.Part
		lacks       []string
		without     []string
	}{
		"all of it":             {reply: fake.Reply{fake.Thinking("Hm"), fake.Text("Yes"), fake.Command{Command: "ls"}}, parts: []view.Part{picture}},
		"without its reasoning": {reply: fake.Reply{fake.Thinking("Hm"), fake.Redacted{}, fake.Text("Yes"), fake.Command{Command: "ls"}}, noReasoning: true},
		"cut inside a call":     {reply: fake.Reply{fake.Thinking("Hm"), fake.Text("Yes"), fake.Thinking("Rye"), fake.Arguments(`{"comm`), fake.Length}, parts: []view.Part{{Text: "Go on"}}},
		"cut inside a thought":  {reply: fake.Reply{fake.Text("Yes"), fake.Thinking("Rye"), fake.Length}, parts: []view.Part{{Text: "Go on"}}},
		"a call that is no JSON": {
			reply: fake.Reply{fake.Thinking("Hm"), fake.Arguments(`["ls"]`), fake.Arguments("ls"), fake.Arguments("")},
		},
		"reasoning that has only a name": {
			reply: fake.Reply{fake.Thinking("Hm"), fake.Command{Command: "ls"}},
			lacks: []string{include}, without: []string{include},
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := fake.New(c.reply, fake.Reply{fake.Text("Done")})
			s.SetModels(fake.Model{ID: "baker-0", Lacks: c.lacks})
			a := connect(t, s)
			first := bareRequest()
			first.Image, first.Without = loadImage, c.without
			reply, err := ask(t, a, first)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ask(t, a, goesOn(first, reply, c.noReasoning, c.parts...)); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestTheServerTakesARequestWithAll(t *testing.T) {
	s := fake.New(fake.Reply{fake.Text("Yes")})
	s.SetModels(fake.Model{ID: "baker-1", Output: 64_000, Efforts: []string{"high"}})
	r := fullRequest()
	r.NoCalls = true
	// Its items are invented, and a call is in it three times.
	r.Chat.Messages = append(r.Chat.Messages[:1], r.Chat.Messages[5:]...)
	r.Chat.Messages[1].Reply.Raw = nil
	if _, err := ask(t, connect(t, s), r); err != nil {
		t.Error(err)
	}
}

func TestStops(t *testing.T) {
	for stop, want := range map[fake.Stop]string{
		fake.End: log.StopEnd, fake.Length: log.StopLength, fake.Refusal: log.StopRefusal,
	} {
		reply, err := ask(t, connect(t, fake.New(fake.Reply{fake.Text("Bread"), stop})), bareRequest())
		if err != nil || reply.Stop != want {
			t.Errorf("%s: got %q, %v", stop, reply.Stop, err)
		}
	}
	const (
		call    = `{"type":"function_call","call_id":"t1","name":"bash","arguments":"{\"command\":\"ls\"}","status":"completed"}`
		half    = `{"type":"function_call","call_id":"t2","name":"bash","arguments":"{\"comm","status":"incomplete"}`
		unnamed = `{"type":"function_call","name":"bash","arguments":"{}"}`
		noWords = `{"type":"message","role":"assistant","content":[]}`
		no      = `{"type":"message","role":"assistant","content":[{"type":"refusal","refusal":"No."}]}`
	)
	atLimit := over("incomplete", `,"incomplete_details":{"reason":"max_output_tokens"}`)
	for name, c := range map[string]struct {
		events []string
		stop   string
		calls  string // their ids
		half   bool
	}{
		"nothing":                     {[]string{over("completed", "")}, log.StopEnd, "", false},
		"a call":                      {[]string{done("0", call), over("completed", "")}, log.StopToolUse, "t1", false},
		"cut after a call":            {[]string{done("0", call), atLimit}, log.StopLength, "t1", false},
		"cut inside the second":       {[]string{done("0", call), done("1", half), atLimit}, log.StopLength, "t1", true},
		"cut, and the item never end": {[]string{done("0", call), added("1", half), atLimit}, log.StopLength, "t1", true},
		"only in the last event":      {[]string{over("completed", `,"output":[`+call+`]`)}, log.StopToolUse, "t1", false},
		"only begun":                  {[]string{added("0", call), over("completed", "")}, log.StopToolUse, "t1", false},
		"no place":                    {[]string{done("0", call), done("0", strings.Replace(call, "t1", "t2", 1)), over("completed", "")}, log.StopToolUse, "t1 t2", false},
		"a call without an id":        {[]string{done("0", unnamed), over("completed", "")}, log.StopToolUse, "call_r1_0", false},
		"a message without a word":    {[]string{done("0", noWords), over("completed", "")}, log.StopEnd, "", false},
		"it refused":                  {[]string{done("0", no), over("completed", "")}, log.StopRefusal, "", false},
	} {
		reply, err := ask(t, connect(t, fake.New(canned(c.events...))), bareRequest())
		var ids []string
		for _, call := range reply.Calls {
			ids = append(ids, call.ID)
		}
		if err != nil || reply.Stop != c.stop || strings.Join(ids, " ") != c.calls || reply.Half != c.half {
			t.Errorf("%s: got %+v, %v", name, reply, err)
		}
		var raws []json.RawMessage
		if err := json.Unmarshal(reply.Raw, &raws); err != nil || c.stop != log.StopRefusal && len(raws) != len(ids) {
			t.Errorf("%s: %s goes back", name, reply.Raw)
		}
	}
}

// Each call is run, so none may come out twice, however a server counts its items.
func TestACallComesOnce(t *testing.T) {
	call := func(id, status, arguments string) string {
		return `{"type":"function_call","call_id":"` + id + `","name":"bash","arguments":"` + arguments + `"` + status + `}`
	}
	const (
		ls, begun = `{\"n\":1}`, `,"status":"in_progress"`
		message   = `{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Look"}]}`
		word      = `{"type":"response.output_text.delta","delta":"Look"}`
	)
	piece := func(place, id string) string {
		return `{"type":"response.function_call_arguments.delta","output_index":` + place + `,"item_id":"` + id + `","delta":"` + ls + `"}`
	}
	// The three events of a call. Without a status is how the API allows it too.
	all := func(place, id, status string) []string {
		return []string{added(place, call(id, status, "")), piece(place, id), done(place, call(id, "", ls))}
	}
	said := []string{added("0", `{"type":"message","role":"assistant","content":[]}`), word, done("0", message)}
	for name, c := range map[string]struct {
		events []string
		want   string // the types of the items that go back, and the ids of calls
	}{
		"nothing is counted":         {slices.Concat(said, all("0", "a", "")), "message a"},
		"nor is it, with a status":   {slices.Concat(said, all("0", "a", begun), all("0", "b", begun)), "message a b"},
		"and no item ends":           {slices.Concat(said[:2], all("0", "a", "")[:2], all("0", "b", begun)[:2]), "message a b"},
		"and none begins":            {slices.Concat(said[1:], all("0", "a", "")[1:], all("0", "b", "")[1:]), "message a b"},
		"only the text is not over":  {slices.Concat(said[1:2], all("0", "a", "")), "message a"},
		"it is over twice":           {append(all("0", "a", ""), done("0", call("a", "", ls))), "a"},
		"all of it comes twice":      {slices.Concat(all("0", "a", begun), all("0", "a", begun)), "a"},
		"and in another place":       {slices.Concat(all("0", "a", begun), all("1", "a", begun)), "a"},
		"only its end is counted":    {[]string{added("0", call("a", begun, "")), piece("0", "a"), done("1", call("a", "", ls))}, "a"},
		"twice in the last event":    {[]string{`{"type":"response.completed","response":{"output":[` + call("a", "", ls) + `,` + call("a", "", ls) + `]}}`}, "a"},
		"it is over again, in short": {[]string{done("0", call("a", "", ls)), done("0", `{"type":"function_call","call_id":"a","name":"bash"}`)}, "a"},
		"the end has no arguments":   {[]string{added("0", call("a", begun, "")), piece("0", "a"), done("0", `{"type":"function_call","call_id":"a","name":"bash"}`)}, "a"},
	} {
		t.Run(name, func(t *testing.T) {
			reply, err := ask(t, connect(t, fake.New(canned(append(c.events, over("completed", ""))...))), bareRequest())
			var back []item
			if err := errors.Join(err, json.Unmarshal(reply.Raw, &back)); err != nil {
				t.Fatal(err)
			}
			var got, ids []string
			for _, i := range back {
				got = append(got, cmp.Or(i.CallID, i.Type))
			}
			for _, call := range reply.Calls {
				if ids = append(ids, call.ID); string(call.Input) != `{"n":1}` {
					t.Errorf("the call %s has the arguments %s", call.ID, call.Input)
				}
			}
			if all := strings.Join(got, " "); all != c.want || strings.TrimPrefix(c.want, "message ") != strings.Join(ids, " ") {
				t.Errorf("the calls are %q, and back go %q", ids, all)
			}
		})
	}
}

// One id on two different calls: nobody knows then which of them a result is for.
func TestTwoCallsWithOneID(t *testing.T) {
	call := func(name, arguments string) string {
		return `{"type":"function_call","call_id":"a","name":"` + name + `","arguments":"` + arguments + `"}`
	}
	const rye, oat = `{\"n\":\"rye\"}`, `{\"n\":\"oat\"}`
	for name, events := range map[string][]string{
		"other arguments":   {done("0", call("bash", rye)), done("1", call("bash", oat))},
		"another tool":      {done("0", call("bash", rye)), done("1", call("read", rye))},
		"in one place":      {done("0", call("bash", rye)), done("0", call("bash", oat))},
		"neither ends":      {added("0", call("bash", "")), added("1", call("read", ""))},
		"only at the end":   {`{"type":"response.completed","response":{"output":[` + call("bash", rye) + `,` + call("bash", oat) + `]}}`},
		"and one more ends": {done("0", call("bash", rye)), done("1", call("bash", oat)), added("2", call("bash", "")), `{"type":"response.completed","response":{"output":[1,2,3]}}`},
	} {
		reply, err := ask(t, connect(t, fake.New(canned(append(events, over("completed", ""))...))), bareRequest())
		if e, ok := errors.AsType[*api.Error](err); !ok || e.Kind != api.Broken || reply.Calls != nil || reply.Raw != nil {
			t.Errorf("%s: got %+v, %v", name, reply, err)
		}
	}
}

// What this code doesn't know goes back as it came, and in its place. The items
// may come in another order than they stand.
func TestRawItems(t *testing.T) {
	s := fake.New(canned(
		`{"type":"response.created","response":{"id":"r1","status":"in_progress"}}`,
		`{"type":"from_later","delta":[1]}`,
		added("0", `{"type":"reasoning","id":"rs_1","summary":[]}`),
		`{"type":"response.reasoning_text.delta","output_index":0,"content_index":0,"delta":"All of it"}`,
		`{"type":"response.reasoning_summary_text.delta","output_index":0,"summary_index":0,"delta":"In short"}`,
		added("1", `{"type":"message","id":"m1","content":[]}`),
		`{"type":"response.output_text.delta","output_index":1,"content_index":0,"delta":"First <b>\u2028"}`,
		done("2", `{"type":"later_item","data": [1.0, 2]}`),
		done("1", `{"type":"message","id":"m1","phase":"commentary","new": {"b":1,"a":2},"content":[{"type":"output_text","text":"First <b>\u2028"}]}`),
		done("0", `{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":"e1/+=="}`),
		over("completed", `,"output":[],"usage":{"input_tokens":12000,"input_tokens_details":{"cached_tokens":4000,"cache_write_tokens":7000},"output_tokens":44,"output_tokens_details":{"reasoning_tokens":30}}`),
	))
	reply, err := ask(t, connect(t, s), bareRequest())
	if err != nil {
		t.Fatal(err)
	}
	want := log.Reply{
		Stop: log.StopEnd, Text: "First <b>\u2028", Thinking: "All of it",
		Usage: &log.Usage{Input: 1000, CacheRead: 4000, CacheWrite: 7000, Output: 44, Thinking: 30},
		Raw: json.RawMessage(`[{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":"e1/+=="},` +
			`{"type":"message","id":"m1","phase":"commentary","new":{"b":1,"a":2},"content":[{"type":"output_text","text":"First <b>\u2028"}]},` +
			`{"type":"later_item","data":[1.0,2]}]`),
	}
	if !reflect.DeepEqual(reply, want) {
		t.Errorf("got  %+v\n%s\nwant %+v\n%s", reply, reply.Raw, want, want.Raw)
	}
}

// Some servers send the words and never the item that they make up.
func TestItemsThatNeverEnd(t *testing.T) {
	word := `{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"Baked"}`
	for name, events := range map[string][]string{
		"begun":           {added("0", `{"type":"message","role":"assistant","content":[]}`), word, over("completed", "")},
		"not even begun":  {word, over("completed", "")},
		"whole at last":   {word, over("completed", `,"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Baked"}]}]`)},
		"never came live": {done("0", `{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Baked"}]}`), over("completed", "")},
	} {
		reply, err := ask(t, connect(t, fake.New(canned(events...))), bareRequest())
		const want = `[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Baked"}]}]`
		if err != nil || reply.Text != "Baked" || string(reply.Raw) != want {
			t.Errorf("%s: got %+v, %s, %v", name, reply, reply.Raw, err)
		}
	}
}

func TestStreamFails(t *testing.T) {
	const word = `{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"Half"}`
	failed := func(code string) string {
		return over("failed", `,"error":{"code":"`+code+`","message":"Hm"},"output":[]`)
	}
	for _, c := range []struct {
		step fake.Step
		kind api.Kind
		text string
	}{
		{fake.HTTPError{Status: 503, Body: `{"error":{"code":null,"message":"Busy"}}`}, api.Overloaded, ""},
		{fake.Reply{fake.Text("Half"), fake.Break{}}, api.Broken, "Half"},
		{fake.Reply{fake.Text("Half"), fake.StreamError{Type: "rate_limit_exceeded", Message: "Busy"}}, api.RateLimit, "Half"},
		{fake.Reply{fake.Text("Half"), fake.StreamError{Type: "brand_new_error", Message: "Odd"}}, api.Broken, "Half"},
		{canned(word, failed("context_length_exceeded")), api.TooBig, "Half"},
		{canned(word, failed("server_error")), api.ServerError, "Half"},
		{canned(word, `{"error":{"code":429,"message":"Slow"}}`), api.RateLimit, "Half"},
		{canned(word), api.Broken, "Half"},
		{canned(word, `[DONE]`), api.Broken, "Half"},
		{canned(word, `{"type":"response.output_text.delta","output_index":"0"}`), api.Broken, "Half"},
		{canned(word, `{"type":"response.completed"}`), api.Broken, "Half"},
		{canned(word, done("0", `[]`)), api.Broken, "Half"},
		{canned(word, `{"type":"response.completed","response":{"status":"cancelled"}}`), api.Broken, "Half"},
	} {
		reply, err := ask(t, connect(t, fake.New(c.step)), bareRequest())
		e, ok := errors.AsType[*api.Error](err)
		if !ok || e.Kind != c.kind || e.Message == "" || strings.HasPrefix(e.Message, "{") || reply.Text != c.text || reply.Raw != nil || reply.Stop != "" {
			t.Errorf("%+v\ngot %+v, %v", c.step, reply, err)
		}
	}
}

// A broken reply keeps the thinking that was finished, but no call.
func TestWhatIsKeptOfABrokenReply(t *testing.T) {
	s := fake.New(fake.Reply{
		fake.Thinking("Rye?"), fake.Text("I will"), fake.Command{Command: "ls"}, fake.Text(" look"), fake.Thinking("Oat"), fake.Break{},
	})
	reply, err := ask(t, connect(t, s), bareRequest())
	if err == nil || reply.Text != "I will\n\n look" || reply.Thinking != "Rye?" || reply.Calls != nil {
		t.Errorf("got %+v, %v", reply, err)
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
