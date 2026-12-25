package fake

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

const tools = `[{"name":"bash","input_schema":{"type":"object"}}]`

// request is a whole request around its messages.
func request(messages string) string {
	return `{"model":"baker-1","max_tokens":100,"stream":true,"system":"You bake.","tools":` + tools +
		`,"thinking":{"type":"adaptive","display":"summarized"},"messages":[` + messages + `]}`
}

// answer is a response that was read to its end.
type answer struct {
	code   int
	header http.Header
	body   string
}

func post(t *testing.T, url, body string) answer {
	t.Helper()
	return read(t, start(t, url, body)) //nolint:bodyclose // read closes it
}

// start sends a request and waits for the head of the answer only.
func start(t *testing.T, url, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url+"/v1/messages", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Api-Key", "k")
	req.Header.Set("Anthropic-Version", "2026-10-21")
	return do(t, req)
}

func get(t *testing.T, url string) answer {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Api-Key", "k")
	req.Header.Set("Anthropic-Version", "2026-10-21")
	return read(t, do(t, req)) //nolint:bodyclose // read closes it
}

func do(t *testing.T, req *http.Request) *http.Response {
	t.Helper()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func read(t *testing.T, resp *http.Response) answer {
	t.Helper()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		data = append(data, "\n"+err.Error()...)
	}
	if err := resp.Body.Close(); err != nil {
		t.Error(err)
	}
	return answer{resp.StatusCode, resp.Header, string(data)}
}

func serve(t *testing.T, s *Server) string {
	t.Helper()
	web := httptest.NewServer(s)
	t.Cleanup(web.Close)
	return web.URL
}

// content joins the blocks of a stream as a client would.
func content(t *testing.T, stream string) string {
	t.Helper()
	var blocks []map[string]any
	inputs := map[int]string{}
	for line := range strings.Lines(stream) {
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		var e struct {
			Type  string
			Index int
			Block map[string]any `json:"content_block"`
			Delta map[string]string
		}
		if json.Unmarshal([]byte(data), &e) != nil {
			continue // a delta that isn't of a block has nulls or no strings
		}
		switch e.Type {
		case "content_block_start":
			blocks = append(blocks, e.Block)
		case "content_block_delta":
			for _, field := range []string{"text", "thinking", "signature"} {
				if piece, ok := e.Delta[field]; ok {
					blocks[e.Index][field] = blocks[e.Index][field].(string) + piece
				}
			}
			inputs[e.Index] += e.Delta["partial_json"]
		}
	}
	for i, input := range inputs {
		if json.Valid([]byte(input)) {
			blocks[i]["input"] = json.RawMessage(input)
		}
	}
	return string(mustJSON(blocks))
}

const hello = `{"role":"user","content":"Hello"}`

func TestPlaysAReply(t *testing.T) {
	s := New(Reply{Thinking("Rye?"), Text("I'll look it up."), Command{Command: "ls", Wait: 5}})
	got := post(t, serve(t, s), request(hello))
	stream := got.body
	if got.code != http.StatusOK || got.header.Get("Request-Id") != "req_1" {
		t.Fatalf("%+v", got)
	}
	var kinds []string
	for line := range strings.Lines(stream) {
		if kind, ok := strings.CutPrefix(line, "event: "); ok && (len(kinds) == 0 || kinds[len(kinds)-1] != strings.TrimSpace(kind)) {
			kinds = append(kinds, strings.TrimSpace(kind))
		}
	}
	block := " content_block_start content_block_delta content_block_stop"
	if got, want := strings.Join(kinds, " "), "message_start ping"+strings.Repeat(block, 3)+" message_delta message_stop"; got != want {
		t.Errorf("events: %s", got)
	}
	blocks := content(t, stream)
	for _, want := range []string{
		`"thinking":"Rye?"`, `"signature":"fake.`, `"text":"I'll look it up."`,
		`{"id":"toolu_01","input":{"command":"ls","wait":5},"name":"bash","type":"tool_use"}`,
	} {
		if !strings.Contains(blocks, want) {
			t.Errorf("no %s in %s", want, blocks)
		}
	}
	if !strings.Contains(stream, `"stop_reason":"tool_use"`) {
		t.Error("the stop reason is not tool_use")
	}
	if v := s.Violations(); v != nil {
		t.Error(v)
	}
	if got := s.Requests(); len(got) != 1 || got[0].Path != "/v1/messages" || got[0].Header.Get("X-Api-Key") != "k" {
		t.Errorf("requests: %+v", got)
	}
}

// Any tool can be called by its name, also one that the request doesn't have.
func TestCallsByName(t *testing.T) {
	s := New(Reply{Call{"mcp", `{"server":"oven"}`}, Call{"show", ""}, Command{Command: "ls"}})
	blocks := content(t, post(t, serve(t, s), strings.Replace(request(hello), `"object"}}]`, `"object"}},{"name":"mcp","input_schema":{"type":"object"}}]`, 1)).body)
	for _, want := range []string{`{"id":"toolu_01","input":{"server":"oven"},"name":"mcp","type":"tool_use"}`, `"input":{},"name":"show"`, `"input":{"command":"ls"},"name":"bash"`} {
		if !strings.Contains(blocks, want) {
			t.Errorf("no %s in %s", want, blocks)
		}
	}
	if v := s.Violations(); v != nil {
		t.Error(v)
	}
}

func TestChanged(t *testing.T) {
	first := `{"role":"user","content":[{"type":"text","text":"Hello"}]}`
	more := `{"role":"user","content":[{"type":"text","text":"Hello"},{"type":"text","text":"Rye!"}]}`
	reply := `,{"role":"assistant","content":[{"type":"text","text":"Hi"}]},` + first
	s := New(slices.Repeat([]Step{Reply{Text("Hi")}}, 7)...)
	url := serve(t, s)
	for _, body := range []string{
		request(first), request(first), request(more), request(more + reply), // each goes on
		request(first + reply), // the first message is shorter
		strings.Replace(request(first+reply), "You bake.", "You garden.", 1),
		request(first),
	} {
		post(t, url, body)
	}
	if got := s.Changed(); !slices.Equal(got, []int{5, 6, 7}) {
		t.Errorf("got %v", got)
	}
	if v := s.Violations(); v != nil {
		t.Error(v)
	}
}

func TestStops(t *testing.T) {
	for reply, want := range map[*Reply]string{
		{Text("Hi")}:         `"stop_reason":"end_turn"`,
		{Text("Hi"), Length}: `"stop_reason":"max_tokens"`,
		{Arguments(`{"command": "cat > `), Length}:   `"stop_reason":"max_tokens"`,
		{Length, Command{Command: "ls"}, Text("Hi")}: `"stop_reason":"max_tokens"`,
		{Refusal, Arguments("{")}:                    `"stop_reason":"refusal"`,
		{Window}:                                     `"stop_reason":"model_context_window_exceeded"`,
		{Refusal}:                                    `"stop_reason":"refusal"`,
	} {
		stream := post(t, serve(t, New(*reply)), request(hello)).body
		if !strings.Contains(stream, want) {
			t.Errorf("no %s in %s", want, stream)
		}
	}
}

func TestFailures(t *testing.T) {
	s := New(
		HTTPError{Status: 529, Header: http.Header{"retry-after": {"3"}}, Body: "busy"},
		Reply{Text("Half"), StreamError{Type: "overloaded_error", Message: "Overloaded"}},
		Reply{Thinking("Half"), Break{}},
	)
	url := serve(t, s)
	if got := post(t, url, request(hello)); got.code != 529 || got.header.Get("Retry-After") != "3" || got.body != "busy" {
		t.Errorf("%+v", got)
	}
	stream := post(t, url, request(hello)).body
	if !strings.HasSuffix(stream, `data: {"error":{"message":"Overloaded","type":"overloaded_error"},"type":"error"}`+"\n\n") ||
		strings.Contains(stream, "content_block_stop") {
		t.Errorf("an error in the stream: %s", stream)
	}
	stream = post(t, url, request(hello)).body
	if !strings.HasSuffix(stream, io.ErrUnexpectedEOF.Error()) || strings.Contains(stream, "signature_delta") {
		t.Errorf("a break: %s", stream)
	}
	if v := s.Violations(); v != nil {
		t.Error(v)
	}
	if got := post(t, url, request(hello)); got.code != http.StatusBadRequest || len(s.Violations()) != 1 {
		t.Errorf("after the script: %+v", got)
	}
}

func TestSilenceLastsUntilItIsReleased(t *testing.T) {
	release := make(chan struct{})
	s := New(Reply{Text("Wait."), Silence(release), Text("Done.")}, Reply{Silence(nil)})
	url := serve(t, s)
	resp := start(t, url, request(hello))
	lines := bufio.NewReader(resp.Body)
	for line := ""; !strings.Contains(line, "Wait."); {
		var err error
		if line, err = lines.ReadString('\n'); err != nil {
			t.Fatal(err)
		}
	}
	close(release)
	rest, err := io.ReadAll(lines)
	if err = errors.Join(err, resp.Body.Close()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rest), "Done.") || !strings.Contains(string(rest), "message_stop") {
		t.Errorf("after the silence: %s", rest)
	}
	// A client that gives up ends a silence too, or the server's Close
	// would hang at the end of this test.
	if err := start(t, url, request(hello)).Body.Close(); err != nil {
		t.Error(err)
	}
}

func TestStrict(t *testing.T) {
	use := `{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"bash","input":{}}]}`
	result := `{"type":"tool_result","tool_use_id":"t1","content":"ok"}`
	user := func(blocks string) string { return `{"role":"user","content":[` + blocks + `]}` }
	for body, want := range map[string]string{
		request(""):                  "at least one message",
		request(hello + "," + hello): "must alternate",
		request(hello + `,{"role":"assistant","content":"Hi"}`):                "must end with a user message",
		request(hello + "," + use + "," + user(`{"type":"text","text":"Hi"}`)): "without `tool_result` blocks immediately after: t1",
		request(hello + "," + use + "," + user(result+","+result)):             "unexpected `tool_use_id`",
		request(user(result)): "unexpected `tool_use_id`",
		request(hello + "," + use + "," + user(`{"type":"text","text":"Hi"},`+result)):   "must come before all other content",
		request(hello + "," + use + "," + user(result) + "," + use + "," + user(result)): "must be unique",
		request(hello + "," + strings.Replace(use, "t1", "t.1", 1) + "," + hello):        "should match pattern",
		request(hello + "," + strings.Replace(use, "{}", `"x"`, 1) + "," + hello):        "Input should be an object",
		request(user(`{"type":"text","text":" "}`)):                                      "non-whitespace",
		request(user(`{"type":"thinking","thinking":"","signature":""}`)):                "can't be in a message",
		request(user(`{"type":"text","text":"Hi","colour":"red"}`)):                      "unknown field",
		request(user("")): "non-empty content",
		request(hello + "," + strings.Replace(use, `"bash"`, `"a b"`, 1) + "," + hello):                                   "name: String should match",
		strings.Replace(request(hello), `"object"}}]`, `"object"}},{"name":"mcp"}]`, 1):                                   "tools.1: it needs a name and",
		strings.Replace(request(hello), `"object"}}]`, `"object"}},{"name":"bash","input_schema":{"type":"object"}}]`, 1): "must be unique",
		strings.Replace(request(hello), `"stream":true`, `"stream":true,"temperature":1`, 1):                              "unknown field",
		strings.Replace(request(hello), `"max_tokens":100,`, "", 1):                                                       "max_tokens",
		request(hello) + "x": "after the JSON value",
		strings.Replace(request(hello), `"model":"baker-1",`, "", 1): "model: Field required",
		strings.Replace(request(hello), `"stream":true,`, "", 1):     "only streams",
		request(user(picture("url", "image/png", "AAAA"))):           "needs base64 data",
		request(user(picture("base64", "", "AAAA"))):                 "needs base64 data",
		request(user(picture("base64", "image/png", ""))):            "needs base64 data",
		request(hello + "," + use + "," + user(`{"type":"tool_result","tool_use_id":"t1","content":[`+picture("base64", "", "AAAA")+`]}`)): "needs base64 data",
	} {
		s := New(Reply{Text("Hi")})
		got := post(t, serve(t, s), body)
		if got.code != http.StatusBadRequest || !strings.Contains(got.body, `"invalid_request_error"`) {
			t.Errorf("%s\ngot %+v", body, got)
		}
		if v := s.Violations(); len(v) != 1 || !strings.Contains(v[0], want) {
			t.Errorf("%s\nviolations %q, want %q", body, v, want)
		}
	}
	good := request(hello + "," + use + "," + user(result+`,{"type":"text","text":"Rye!","cache_control":{"type":"ephemeral"}}`))
	s := New(Reply{Text("Hi")})
	if got := post(t, serve(t, s), good); got.code != http.StatusOK {
		t.Errorf("a good request got %+v", got)
	}
}

func picture(kind, media, data string) string {
	return `{"type":"image","source":{"type":"` + kind + `","media_type":"` + media + `","data":"` + data + `"}}`
}

func TestNeedsItsHeaders(t *testing.T) {
	const version = "Anthropic-Version"
	for _, c := range []struct {
		header map[string]string
		status int
		want   string
	}{
		{map[string]string{version: "2026-10-21"}, http.StatusUnauthorized, "x-api-key header is required"},
		{map[string]string{"X-Api-Key": "k"}, http.StatusBadRequest, "anthropic-version: header is required"},
		{map[string]string{"X-Api-Key": "k", version: "2026-10-21"}, http.StatusOK, ""},
		{map[string]string{"Authorization": "Bearer k", version: "2026-10-21"}, http.StatusOK, ""},
	} {
		s := New(Reply{Text("Hi")})
		r := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(request(hello)))
		for name, value := range c.header {
			r.Header.Set(name, value)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != c.status || !strings.Contains(w.Body.String(), c.want) || (s.Violations() == nil) != (c.want == "") {
			t.Errorf("%v: %d %s, violations %q", c.header, w.Code, w.Body, s.Violations())
		}
	}
}

// Thinking that wasn't asked for has no text, and its signature is still
// good.
func TestThinkingIsShownOnlyIfAskedFor(t *testing.T) {
	quiet := func(messages string) string {
		return strings.Replace(request(messages), `,"display":"summarized"`, "", 1)
	}
	s := New(Reply{Thinking("Rye?"), Text("Yes")}, Reply{Text("Hi")})
	url := serve(t, s)
	blocks := content(t, post(t, url, quiet(hello)).body)
	if strings.Contains(blocks, "Rye?") || !strings.Contains(blocks, `"thinking":""`) {
		t.Errorf("got %s", blocks)
	}
	if got := post(t, url, quiet(hello+`,{"role":"assistant","content":`+blocks+"},"+hello)); got.code != http.StatusOK {
		t.Errorf("sent back: %+v", got)
	}
}

func TestThinkingMustFitWhatCameBefore(t *testing.T) {
	s := New()
	url := serve(t, s)
	// Three replies with thinking, each to all that came before.
	turn := func(messages, text string) string {
		s.Add(Reply{Thinking(text), Text("Said " + text)})
		got := post(t, url, request(messages))
		if got.code != http.StatusOK {
			t.Fatal(got.body)
		}
		return `{"role":"assistant","content":` + content(t, got.body) + "}"
	}
	q := []string{hello, `{"role":"user","content":"More"}`, `{"role":"user","content":"Last"}`, `{"role":"user","content":"Now"}`}
	a1 := turn(q[0], "one")
	a2 := turn(strings.Join([]string{q[0], a1, q[1]}, ","), "two")
	a3 := turn(strings.Join([]string{q[0], a1, q[1], a2, q[2]}, ","), "three")
	bare := func(reply string) string { // without its thinking
		_, text, _ := strings.Cut(reply, `{"text":`)
		return `{"role":"assistant","content":[{"text":` + text
	}
	all := func(parts ...string) string { return request(strings.Join(parts, ",")) }

	const bound = "bound to a different conversation"
	for name, c := range map[string]struct{ body, want string }{
		"untouched":            {all(q[0], a1, q[1], a2, q[2], a3, q[3]), ""},
		"written another way":  {strings.ReplaceAll(all(`{"content":[{"text":"Hello","type":"text"}],"role":"user"}`, a1, q[1], a2, q[2], a3, q[3]), `":"`, `" : "`), ""},
		"with a cache mark":    {all(`{"role":"user","content":[{"type":"text","text":"Hello","cache_control":{"type":"ephemeral"}}]}`, a1, q[1]), ""},
		"cut at the end":       {all(q[0], a1, q[1], a2, q[3]), ""},
		"without the oldest":   {all(q[0], bare(a1), q[1], a2, q[2], a3, q[3]), ""},
		"without the newest":   {all(q[0], a1, q[1], a2, q[2], bare(a3), q[3]), ""},
		"without any":          {all(q[0], bare(a1), q[1], bare(a2), q[2], bare(a3), q[3]), ""},
		"without a middle one": {all(q[0], a1, q[1], bare(a2), q[2], a3, q[3]), bound},
		"after another word":   {all(q[1], a1, q[1]), bound},
		"after a cut":          {all(q[1], a2, q[2]), bound},
		"with another system":  {strings.Replace(all(q[0], a1, q[1]), "You bake.", "You garden.", 1), bound},
		"with another tool":    {strings.Replace(all(q[0], a1, q[1]), `"bash"`, `"sh"`, 1), bound},
		"with other text":      {strings.Replace(all(q[0], a1, q[1]), `"thinking":"one"`, `"thinking":"won"`, 1), "cannot be modified"},
		"with no signature":    {strings.Replace(all(q[0], a1, q[1]), `"signature":"fake`, `"signature":"real`, 1), "Invalid `signature`"},
	} {
		before := len(s.Violations())
		s.Add(Reply{Text("Hi")})
		got := post(t, url, c.body)
		if ok := got.code == http.StatusOK; ok != (c.want == "") || !strings.Contains(got.body, c.want) {
			t.Errorf("%s: %+v", name, got)
		}
		if refused := len(s.Violations()) > before; refused != (c.want != "") {
			t.Errorf("%s: violations %q", name, s.Violations()[before:])
		}
	}
}

func TestLimits(t *testing.T) {
	image := picture("base64", "image/png", strings.Repeat("A", 4000))
	body := request(`{"role":"user","content":[` + image + "," + image + `]}`)
	for _, c := range []struct {
		limits Limits
		status int
		want   string
	}{
		{Limits{Bytes: 8000}, http.StatusRequestEntityTooLarge, "request_too_large"},
		{Limits{Tokens: 50}, http.StatusBadRequest, "prompt is too long: "},
		{Limits{Images: 1}, http.StatusBadRequest, "too many images: 2"},
		{Limits{Tokens: 50, Code: "context_length_exceeded"}, http.StatusBadRequest, `"details":{"error_code":"context_length_exceeded"}`},
		{Limits{Bytes: 9000, Tokens: 200, Images: 2}, http.StatusOK, "Fits"},
	} {
		s := New(Reply{Text("Fits")})
		s.SetLimits(c.limits)
		got := post(t, serve(t, s), body)
		if got.code != c.status || !strings.Contains(got.body, c.want) {
			t.Errorf("%+v: %+v", c.limits, got)
		}
		if v := s.Violations(); v != nil {
			t.Errorf("a size is no violation: %q", v)
		}
	}
}

func TestModelList(t *testing.T) {
	s := New()
	url := serve(t, s)
	if got := get(t, url+"/v1/models"); got.code != http.StatusNotFound {
		t.Errorf("without a list: %+v", got)
	}
	type page struct {
		Data []json.RawMessage
		More bool   `json:"has_more"`
		Last string `json:"last_id"`
	}
	list := func(query string) (p page) {
		if err := json.Unmarshal([]byte(get(t, url+"/v1/models"+query).body), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	s.SetModels(Model{ID: "baker-1", Name: "Baker", Window: 1000, Output: 100, Adaptive: true, Efforts: []string{"low"}}, Model{ID: "baker-0"})
	first := list("?limit=1")
	if !first.More || first.Last != "baker-1" || len(first.Data) != 1 {
		t.Fatalf("the first page: %+v", first)
	}
	want := `{"capabilities":{"effort":{"high":{"supported":false},"low":{"supported":true},"max":{"supported":false},` +
		`"medium":{"supported":false},"supported":true,"xhigh":{"supported":false}},` +
		`"thinking":{"supported":true,"types":{"adaptive":{"supported":true}}}},"display_name":"Baker",` +
		`"id":"baker-1","max_input_tokens":1000,"max_tokens":100,"type":"model"}`
	if got := string(first.Data[0]); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if second := list("?limit=1&after_id=baker-1"); second.More || second.Last != "baker-0" {
		t.Errorf("the second page: %+v", second)
	}
	if v := s.Violations(); v != nil {
		t.Error(v)
	}
}

func TestUnknownAddress(t *testing.T) {
	s := New()
	if got := get(t, serve(t, s)+"/v2/chat"); got.code != http.StatusNotFound || len(s.Violations()) != 1 {
		t.Errorf("%+v, %q", got, s.Violations())
	}
}
