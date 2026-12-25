package fake

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// messagesOf is a whole request around its messages.
func messagesOf(messages ...string) string {
	return `{"model":"baker-1","stream":true,"stream_options":{"include_usage":true},"tools":[{"type":"function","function":{"name":"bash","parameters":{"type":"object"}}}],` +
		`"messages":[{"role":"system","content":"You bake."},` + strings.Join(messages, ",") + `]}`
}

const userSays = `{"role":"user","content":"Hello"}`

func postChat(t *testing.T, url, body string) answer {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url+"/v1/chat/completions", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer k")
	return read(t, do(t, req)) //nolint:bodyclose // read closes it
}

func TestChatPlaysAReply(t *testing.T) {
	s := New(Reply{Thinking("Rye?"), Text("I look."), Command{Command: "ls"}}, Reply{Text("Half"), Length}, Reply{Text("No"), Refusal})
	url := serve(t, s)
	got := postChat(t, url, messagesOf(userSays)).body
	at := -1
	for _, want := range []string{
		`"role":"assistant"`, `"reasoning_content":"Rye?"`, `"signature":"fake.`, `"content":"I look."`, `"id":"call_01"`,
		`"arguments":"{\"comma"`, `"finish_reason":"tool_calls"`, `"usage":{`, "data: [DONE]\n\n",
	} {
		next := strings.Index(got, want)
		if next < 0 || next < at {
			t.Errorf("%s is not in its place in\n%s", want, got)
		}
		at = next
	}
	if got := postChat(t, url, strings.Replace(messagesOf(userSays), `"include_usage":true`, "", 1)).body; !strings.Contains(got, `"finish_reason":"length"`) || strings.Contains(got, `"usage"`) {
		t.Errorf("cut short and with no usage asked for it is\n%s", got)
	}
	if got := postChat(t, url, messagesOf(userSays)).body; !strings.Contains(got, `"finish_reason":"content_filter"`) {
		t.Errorf("refused it is\n%s", got)
	}
	if v := s.Violations(); v != nil {
		t.Errorf("violations %q", v)
	}
}

// signed gives the thinking that a server has put into a reply to a request.
func signed(t *testing.T, stream string) string {
	t.Helper()
	for line := range strings.Lines(stream) {
		var e struct {
			Choices []struct {
				Delta struct {
					Details []chatDetail `json:"reasoning_details"`
				}
			}
		}
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok || json.Unmarshal([]byte(data), &e) != nil || len(e.Choices) == 0 {
			continue
		}
		for _, d := range e.Choices[0].Delta.Details {
			if d.Signature != "" {
				return d.Signature
			}
		}
	}
	t.Fatalf("nothing is signed in\n%s", stream)
	return ""
}

func TestChatChecksMessages(t *testing.T) {
	signature := signed(t, postChat(t, serve(t, New(Reply{Thinking("Rye?"), Command{Command: "ls"}})), messagesOf(userSays)).body)
	const (
		call     = `"content":null,"tool_calls":[{"id":"call_01","type":"function","function":{"name":"bash","arguments":"{}"}}]}`
		result   = `{"role":"tool","tool_call_id":"call_01","content":"rye"}`
		thoughts = `{"role":"assistant","reasoning_content":"Rye?","reasoning_details":[{"type":"reasoning.text","index":0,"text":"Rye?","signature":"`
	)
	bare, whole := `{"role":"assistant",`+call, thoughts+signature+`"}],`+call
	picture := `{"role":"user","content":[{"type":"text","text":"Look"},{"type":"image_url","image_url":{"url":"data:image/png;base64,YQ=="}}]}`
	for name, c := range map[string]struct {
		messages []string
		want     string // "" if it is good
	}{
		"whole":                       {[]string{userSays, whole, result}, ""},
		"without the thinking":        {[]string{userSays, bare, result}, ""},
		"another beginning":           {[]string{strings.Replace(userSays, "Hello", "Bye", 1), whole, result}, "bound to a different conversation"},
		"other words":                 {[]string{userSays, strings.Replace(whole, `"text":"Rye?"`, `"text":"Oat?"`, 1), result}, "cannot be modified"},
		"others in the second field":  {[]string{userSays, strings.Replace(whole, `content":"Rye?"`, `content":"Oat?"`, 1), result}, "not what the model thought"},
		"a call without a result":     {[]string{userSays, bare, userSays}, "No tool output found"},
		"a result without a call":     {[]string{userSays, bare, result, result}, "no call waits"},
		"a result in place of a turn": {[]string{userSays, result}, "can't stand after 'user'"},
		"the user twice":              {[]string{userSays, userSays}, "can't stand after 'user'"},
		"the model's word last":       {[]string{userSays, `{"role":"assistant","content":"Hi"}`}, "nothing to answer"},
		"an unknown field":            {[]string{`{"role":"user","content":"Hello","colour":"red"}`}, "messages[1].colour"},
		"no words":                    {[]string{`{"role":"user","content":" "}`}, "no empty text"},
		"a picture":                   {[]string{picture}, ""},
		"a picture in a result":       {[]string{userSays, bare, strings.Replace(picture, `"user"`, `"tool","tool_call_id":"call_01"`, 1)}, "expected a string"},
		"no picture":                  {[]string{strings.Replace(picture, "data:image/png;base64,YQ==", "http://bakery.example/a.png", 1)}, "base64-encoded data URL"},
	} {
		s := New(Reply{Text("Done")})
		got := postChat(t, serve(t, s), messagesOf(c.messages...))
		if (got.code == http.StatusOK) != (c.want == "") || !strings.Contains(got.body, c.want) {
			t.Errorf("%s: got %+v", name, got)
		}
		if v := s.Violations(); (v == nil) != (c.want == "") {
			t.Errorf("%s: violations %q", name, v)
		}
	}
}

func TestChatStrictFields(t *testing.T) {
	with := func(more string) string {
		return strings.Replace(messagesOf(userSays), `"stream":true,`, `"stream":true,`+more, 1)
	}
	able := Model{ID: "baker-1", Efforts: []string{"low", "high"}}
	silent, lacks, elsewhere := able, able, able
	silent.Silent, elsewhere.APIs = true, []string{"responses"}
	lacks.Lacks = []string{"store"}
	for name, c := range map[string]struct {
		body  string
		model Model
		want  string
		fault bool // it is a violation too
	}{
		"an effort":            {with(`"reasoning_effort":"low",`), able, "", false},
		"one it doesn't take":  {with(`"reasoning_effort":"max",`), silent, `"param":"reasoning_effort"`, false},
		"of a model in a list": {with(`"reasoning_effort":"max",`), able, "Supported values are: 'low', and 'high'.", true},
		"a field it lacks":     {with(`"store":false,`), lacks, "Unknown parameter: 'store'.", false},
		"without it":           {with(""), lacks, "", false},
		"over another API":     {with(""), elsewhere, `"code":"model_not_found"`, false},
		"it is to be kept":     {with(`"store":true,`), able, `"param":"store"`, true},
		"an unknown field":     {with(`"colour":"red",`), able, "Unknown parameter: 'colour'", true},
	} {
		s := New(Reply{Text("Hi")})
		s.SetModels(c.model)
		got := postChat(t, serve(t, s), c.body)
		if (got.code == http.StatusOK) != (c.want == "") || !strings.Contains(got.body, c.want) {
			t.Errorf("%s: got %+v", name, got)
		}
		if v := s.Violations(); (v != nil) != c.fault {
			t.Errorf("%s: violations %q", name, v)
		}
	}
}

func TestChatChanged(t *testing.T) {
	s := New(Reply{Text("Hi")}, Reply{Text("Hi")}, Reply{Text("Hi")}, Reply{Text("Hi")})
	url := serve(t, s)
	more := strings.Replace(userSays, "Hello", `Hello\n\nNow`, 1)
	for _, messages := range [][]string{
		{userSays}, {more}, {more, `{"role":"assistant","content":"Hi"}`, userSays}, {strings.Replace(more, "Hello", "Bye", 1)},
	} {
		postChat(t, url, messagesOf(messages...))
	}
	if got := s.Changed(); !slices.Equal(got, []int{4}) {
		t.Errorf("got %v", got)
	}
}
