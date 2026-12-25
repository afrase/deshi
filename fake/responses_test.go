package fake

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
)

const functions = `[{"type":"function","name":"bash","parameters":{"type":"object"},"strict":false}]`

// items is a whole request around its input.
func items(input ...string) string {
	return `{"model":"baker-1","stream":true,"store":false,"reasoning":{"summary":"auto"},"include":["reasoning.encrypted_content"],"tools":` +
		functions + `,"input":[{"type":"message","role":"developer","content":[{"type":"input_text","text":"You bake."}]},` + strings.Join(input, ",") + `]}`
}

const userItem = `{"type":"message","role":"user","content":[{"type":"input_text","text":"Hello"}]}`

func postItems(t *testing.T, url, body string) answer {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url+"/v1/responses", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer k")
	return read(t, do(t, req)) //nolint:bodyclose // read closes it
}

// outputOf gives the items of a finished reply, and the kinds of its events.
func outputOf(t *testing.T, stream string) (output, kinds []string) {
	t.Helper()
	for line := range strings.Lines(stream) {
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		var e struct {
			Type     string
			Item     json.RawMessage
			Response struct{ Output []json.RawMessage }
		}
		if err := json.Unmarshal([]byte(data), &e); err != nil {
			t.Fatal(err)
		}
		if len(kinds) == 0 || kinds[len(kinds)-1] != e.Type {
			kinds = append(kinds, e.Type)
		}
		if e.Type == "response.output_item.done" {
			output = append(output, string(e.Item))
		}
		if last := e.Response.Output; len(last) > 0 && len(last) != len(output) {
			t.Errorf("the last event has %d items of %d", len(last), len(output))
		}
	}
	return output, kinds
}

func TestResponsesPlaysAReply(t *testing.T) {
	s := New(Reply{Thinking("Rye?"), Text("I look."), Command{Command: "ls"}}, Reply{Text("Half"), Arguments(`{"comm`), Length})
	url := serve(t, s)
	output, kinds := outputOf(t, postItems(t, url, items(userItem)).body)
	want := []string{
		"response.created", "response.in_progress",
		"response.output_item.added", "response.reasoning_summary_part.added", "response.reasoning_summary_text.delta", "response.reasoning_summary_text.done", "response.output_item.done",
		"response.output_item.added", "response.content_part.added", "response.output_text.delta", "response.output_text.done", "response.content_part.done", "response.output_item.done",
		"response.output_item.added", "response.function_call_arguments.delta", "response.output_item.done",
		"response.completed",
	}
	if !slices.Equal(kinds, want) {
		t.Errorf("got the events %q", kinds)
	}
	if len(output) != 3 || !strings.Contains(output[2], `"arguments":"{\"command\":\"ls\"}"`) {
		t.Fatalf("got the items %q", output)
	}
	output, kinds = outputOf(t, postItems(t, url, items(userItem)).body)
	if kinds[len(kinds)-1] != "response.incomplete" || !strings.Contains(output[1], `"status":"incomplete"`) || strings.Contains(output[0], "incomplete") {
		t.Errorf("cut short it has %q and %q", kinds, output)
	}
	if v := s.Violations(); v != nil {
		t.Errorf("violations %q", v)
	}
}

// What a reply was made of has to go back whole or without all reasoning.
func TestResponsesGoBack(t *testing.T) {
	url := serve(t, New(Reply{Thinking("Rye?"), Text("I look."), Command{Command: "ls"}}))
	output, _ := outputOf(t, postItems(t, url, items(userItem)).body)
	thought, said, call := output[0], output[1], output[2]
	const result = `{"type":"function_call_output","call_id":"call_04","output":"rye"}`
	noID := func(item string) string {
		return strings.Replace(strings.Replace(item, `"id":"msg_02_with_rs_01",`, "", 1), `"id":"fc_03",`, "", 1)
	}
	for name, c := range map[string]struct {
		input []string
		want  string // "" if it is good
	}{
		"whole":                      {[]string{userItem, thought, said, call, result}, ""},
		"without the reasoning":      {[]string{userItem, noID(said), noID(call), result}, ""},
		"with an id that needs it":   {[]string{userItem, said, call, result}, "without its required 'reasoning' item"},
		"reasoning alone":            {[]string{userItem, thought, result}, "without its required following item"},
		"another beginning":          {[]string{strings.Replace(userItem, "Hello", "Bye", 1), thought, said, call, result}, "invalid_encrypted_content"},
		"reasoning that was not got": {[]string{userItem, `{"type":"reasoning","id":"rs_01","summary":[]}`, noID(said), call, result}, "Item with id 'rs_01' not found"},
		"a call without a result":    {[]string{userItem, thought, said, call, userItem}, "No tool output found"},
		"a result without a call":    {[]string{userItem, result}, "No tool call found"},
		"an unknown field":           {[]string{userItem, `{"type":"message","colour":"red"}`}, "input[2].colour"},
		"the model's word last":      {[]string{userItem, noID(said)}, "nothing to answer"},
		"a picture in a result": {[]string{userItem, thought, said, call, strings.Replace(result, `"rye"`,
			`[{"type":"input_text","text":"rye"},{"type":"input_image","image_url":"data:image/png;base64,YQ=="}]`, 1)}, ""},
		"no picture": {[]string{userItem, `{"type":"message","role":"user","content":[{"type":"input_image","image_url":"http://bakery.example/a.png"}]}`}, "base64-encoded data URL"},
	} {
		s := New(Reply{Text("Done")})
		got := postItems(t, serve(t, s), items(c.input...))
		if (got.code == http.StatusOK) != (c.want == "") || !strings.Contains(got.body, c.want) {
			t.Errorf("%s: got %+v", name, got)
		}
		if v := s.Violations(); (v == nil) != (c.want == "") {
			t.Errorf("%s: violations %q", name, v)
		}
	}
}

func TestResponsesStrictFields(t *testing.T) {
	with := func(old, instead string) string { return strings.Replace(items(userItem), old, instead, 1) }
	effort := func(level string) string { return with(`"summary":"auto"`, `"effort":"`+level+`"`) }
	able := Model{ID: "baker-1", Efforts: []string{"low", "high"}}
	silent := able
	silent.Silent = true
	lacks := able
	lacks.Lacks = []string{"include", "reasoning.summary"}
	odd := lacks
	odd.Refuses = HTTPError{Status: http.StatusTeapot, Body: "what?"}
	chat := Model{ID: "baker-1", APIs: []string{"messages"}}
	elsewhere := chat
	elsewhere.Elsewhere = HTTPError{Status: http.StatusBadRequest, Body: "use /v1/messages"}
	for name, c := range map[string]struct {
		body  string
		model Model
		want  string // "" if it is good
		fault bool   // the client should have known
	}{
		"a level it takes":      {effort("low"), able, "", false},
		"one it doesn't":        {effort("max"), able, `Supported values are: 'low', and 'high'.`, true},
		"one of a silent model": {effort("max"), silent, `"code":"unsupported_value"`, false},
		"one that is none":      {effort("mild"), silent, `'none', 'minimal', 'low'`, false},
		"no levels at all":      {effort("low"), Model{ID: "baker-1", Silent: true}, `"param":"reasoning.effort"`, false},
		"fields it lacks":       {with("", ""), lacks, `Unknown parameter: 'include'.`, false},
		"the same in odd words": {with("", ""), odd, "what?", false},
		"without them":          {with(`"reasoning":{"summary":"auto"},"include":["reasoning.encrypted_content"],`, ""), lacks, "", false},
		"over another API":      {with("", ""), chat, `"code":"model_not_found"`, false},
		"and in its own words":  {with("", ""), elsewhere, "use /v1/messages", false},
		"it is to be kept":      {with(`"store":false`, `"store":true`), able, `"param":"store"`, true},
		"a strict tool":         {with(`"strict":false`, `"strict":true`), able, "strict schema", true},
		"an unknown field":      {with(`"stream":true`, `"stream":true,"colour":"red"`), able, `Unknown parameter: 'colour'`, true},
	} {
		s := New(Reply{Text("Hi")})
		s.SetModels(c.model)
		got := postItems(t, serve(t, s), c.body)
		if (got.code == http.StatusOK) != (c.want == "") || !strings.Contains(got.body, c.want) {
			t.Errorf("%s: got %+v", name, got)
		}
		if v := s.Violations(); (v != nil) != c.fault {
			t.Errorf("%s: violations %q", name, v)
		}
	}
}

// A server need not have both APIs.
func TestAServerWithoutAnAPI(t *testing.T) {
	s := New(Reply{Text("Hi")})
	s.SetAPIs("messages")
	url := serve(t, s)
	if got := postItems(t, url, items(userItem)); got.code != http.StatusNotFound {
		t.Errorf("got %+v", got)
	}
	if got := post(t, url, request(hello)); got.code != http.StatusOK || s.Violations() != nil {
		t.Errorf("got %+v, %q", got, s.Violations())
	}
}

func TestResponsesChanged(t *testing.T) {
	s := New(Reply{Text("Hi")}, Reply{Text("Hi")}, Reply{Text("Hi")})
	url := serve(t, s)
	more := strings.Replace(userItem, `"}]}`, `"},{"type":"input_text","text":"Now"}]}`, 1)
	for _, input := range []string{userItem, more, strings.Replace(more, "Hello", "Bye", 1)} {
		postItems(t, url, items(input))
	}
	if got := s.Changed(); !slices.Equal(got, []int{3}) {
		t.Errorf("got %v", got)
	}
}
