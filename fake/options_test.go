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

// Of a silent model nobody can know what it takes, so to try is no violation.
func TestASilentModel(t *testing.T) {
	with := func(fields string) string {
		return strings.Replace(request(hello), `"thinking":{"type":"adaptive","display":"summarized"}`, fields, 1)
	}
	both := `"thinking":{"type":"adaptive"},"output_config":{"effort":"max"}`
	effort := `"output_config":{"effort":"max"}`
	odd := HTTPError{Status: http.StatusUnprocessableEntity, Body: "what?"}
	for _, c := range []struct {
		model  Model
		fields string
		code   int
		want   string
	}{
		{Model{}, both, http.StatusBadRequest, "adaptive thinking is not supported"},
		{Model{Adaptive: true}, both, http.StatusBadRequest, "output_config.effort"},
		{Model{}, effort, http.StatusBadRequest, "output_config.effort"},
		{Model{Refuses: odd}, effort, http.StatusUnprocessableEntity, "what?"},
		{Model{Refuses: Reply{StreamError{"odd_error", "Hm"}}}, effort, http.StatusOK, `"odd_error"`},
		{Model{Adaptive: true, Efforts: []string{"max"}, Refuses: odd}, both, http.StatusOK, "Fits"},
		{Model{Refuses: odd}, `"metadata":{}`, http.StatusOK, "Fits"},
	} {
		c.model.ID, c.model.Silent = "baker-1", true
		s := New(Reply{Text("Fits")})
		s.SetModels(c.model)
		s.SetLimits(Limits{Tokens: 1000})
		url := serve(t, s)
		if got := post(t, url, with(c.fields)); got.code != c.code || !strings.Contains(got.body, c.want) {
			t.Errorf("%+v, %s: got %+v", c.model, c.fields, got)
		}
		if v := s.Violations(); v != nil {
			t.Errorf("%+v, %s: violations %q", c.model, c.fields, v)
		}
		if got := get(t, url+"/v1/models").body; !strings.Contains(got, `[{"display_name":"baker-1","id":"baker-1","type":"model"}]`) {
			t.Errorf("the list is %s", got)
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

// A reply is of a chat and the model list is of none.
func TestTheSessionHeader(t *testing.T) {
	s := New(Reply{Text("Hi")}, Reply{Text("Hi")}, Reply{Text("Hi")})
	s.SetModels(Model{ID: "baker-1", Adaptive: true})
	url := serve(t, s)
	ask := func(method, session string) int {
		path, body := "/v1/models", ""
		if method == http.MethodPost {
			path, body = "/v1/messages", request(hello)
		}
		r, err := http.NewRequest(method, url+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Header = http.Header{"X-Api-Key": {"k"}, "Anthropic-Version": {"2026-10-21"}, "X-Loaf": {session}}
		return read(t, do(t, r)).code //nolint:bodyclose // read closes it
	}
	if a, b := ask(http.MethodPost, ""), ask(http.MethodGet, "l1"); a != http.StatusOK || b != http.StatusOK {
		t.Errorf("a server that doesn't look answers %d and %d", a, b)
	}
	s.SetSessionHeader("x-loaf")
	for _, c := range []struct {
		method, session string
		want            int
	}{
		{http.MethodPost, "l1", http.StatusOK},
		{http.MethodPost, "", http.StatusBadRequest},
		{http.MethodGet, "", http.StatusOK},
		{http.MethodGet, "l1", http.StatusBadRequest},
	} {
		if got := ask(c.method, c.session); got != c.want {
			t.Errorf("%s with %q: got %d", c.method, c.session, got)
		}
	}
	if v := s.Violations(); len(v) != 2 {
		t.Errorf("violations %q", v)
	}
}

func TestModelInfo(t *testing.T) {
	s := New()
	s.SetModels(Model{ID: "loaf", Name: "Loaf", Window: 200_000, Output: 8000, Efforts: []string{"low"}, Silent: true}, Model{ID: "bun"})
	url := serve(t, s)
	for form, want := range map[Info][]string{
		InfoGroups: {
			`{"max_input_tokens":200000.0,"max_output_tokens":8000.0,"mode":"chat","model_group":"loaf","model_name":"Loaf","supports_reasoning":true}`,
			`{"max_input_tokens":null,"max_output_tokens":null,"mode":"chat","model_group":"bun","model_name":"bun","supports_reasoning":false}`,
		},
		InfoDeployments: {
			`"model_info":{"max_input_tokens":200000,"max_output_tokens":8000,"mode":"chat","supports_reasoning":true},"model_name":"loaf"`,
			`"model_info":{"max_input_tokens":null,"max_output_tokens":null,"mode":"chat","supports_reasoning":false},"model_name":"bun"`,
		},
	} {
		s.SetInfo()
		if got := get(t, url+string(form)); got.code != http.StatusNotFound {
			t.Errorf("%s: a server without it answers %+v", form, got)
		}
		s.SetInfo(form)
		got := get(t, url+string(form))
		for _, entry := range want {
			if got.code != http.StatusOK || !strings.Contains(got.body, entry) {
				t.Errorf("%s: no %s in %+v", form, entry, got)
			}
		}
	}
	if v := s.Violations(); v != nil {
		t.Errorf("violations %q", v)
	}
}
