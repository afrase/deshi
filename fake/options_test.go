package fake

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStrictOptions(t *testing.T) {
	with := func(old, instead string) string { return strings.Replace(request(hello), old, instead, 1) }
	model := func(field string) string { return with(`"max_tokens":100`, `"max_tokens":100,`+field) }
	small := []Model{{ID: "baker-1", Output: 50}}
	able := []Model{{ID: "baker-1", Output: 100, Adaptive: true, Efforts: []string{"low"}}}
	for _, c := range []struct {
		body   string
		models []Model
		want   string // "" if it is good
	}{
		{model(`"cache_control":{"type":"ephemeral"},"tool_choice":{"type":"none"},"output_config":{"effort":"max"}`), nil, ""},
		{model(`"output_config":{"effort":"low"}`), able, ""},
		{model(`"output_config":{"effort":"high"}`), able, "output_config.effort"},
		{model(`"output_config":{"effort":"huge"}`), nil, "output_config.effort"},
		{model(`"output_config":{"colour":"red"}`), nil, "unknown field"},
		{model(`"cache_control":{"type":"forever"}`), nil, "cache_control"},
		{model(`"tool_choice":{"type":"any"}`), nil, "tool_choice"},
		{request(hello), small, "maximum allowed number of output tokens"},
		{with(`"max_tokens":100`, `"max_tokens":50`), small, "adaptive thinking is not supported"},
		{with(`"type":"adaptive"`, `"type":"enabled"`), nil, "thinking.type"},
		{with(`{"type":"object"}`, `{"type":"array"}`), nil, "input_schema of the type object"},
		{with(`"name":"bash",`, ""), nil, "needs a name"},
		{with(`"name":"bash",`, `"name":"bash","strictly":true,`), nil, "tools: "},
		{with(tools, `[]`), nil, ""},
		{request(`{"role":"user","content":[` + picture("base64", "image/png", "not base64") + `]}`), nil, "needs base64 data"},
	} {
		s := New(Reply{Text("Hi")})
		if c.models != nil {
			s.SetModels(c.models...)
		}
		got := post(t, serve(t, s), c.body)
		if (got.code == http.StatusOK) != (c.want == "") || !strings.Contains(got.body, c.want) {
			t.Errorf("%s\ngot %+v, want %q", c.body, got, c.want)
		}
		if v := s.Violations(); (v == nil) != (c.want == "") {
			t.Errorf("%s\nviolations %q", c.body, v)
		}
	}
}

func TestRedactedThinkingGoesBack(t *testing.T) {
	s := New(Reply{Thinking("Rye?"), Redacted{}, Text("Yes")})
	url := serve(t, s)
	blocks := content(t, post(t, url, request(hello)).body)
	if !strings.Contains(blocks, `"type":"redacted_thinking"`) {
		t.Fatalf("got %s", blocks)
	}
	back := func(blocks string) string { return hello + `,{"role":"assistant","content":` + blocks + "}," + hello }
	s.Add(Reply{Text("Hi")})
	if got := post(t, url, request(back(blocks))); got.code != http.StatusOK {
		t.Errorf("sent back: %+v", got)
	}
	changed := strings.Replace(blocks, `"data":"fake.`, `"data":"fake.0`, 1)
	if got := post(t, url, request(back(changed))); !strings.Contains(got.body, "bound to a different conversation") {
		t.Errorf("sent back changed: %+v", got)
	}
}

func TestModelListNeedsItsHeaders(t *testing.T) {
	s := New()
	s.SetModels(Model{ID: "baker-1"})
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/models", http.NoBody))
	if w.Code != http.StatusUnauthorized || len(s.Violations()) != 1 {
		t.Errorf("%d %s, violations %q", w.Code, w.Body, s.Violations())
	}
}
