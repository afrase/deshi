package api

import (
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/afrase/deshi/internal/connect"
)

// What each kind of server says of a model, in its own words. That it says
// nothing is another answer than no.
func TestWhatAListSays(t *testing.T) {
	for entry, want := range map[string]string{
		`"object":"model","owned_by":"bakery"`: `0/0 null|null`,
		// LiteLLM.
		`"supported_endpoints":["/v1/chat/completions","/v1/messages/"],"mode":"chat","max_input_tokens":200000,"max_output_tokens":8000`: `200000/8000 null|null messages,chat`,
		`"supported_endpoints":["/v1/embeddings"],"mode":"embedding"`:                                                                     `0/0 null|null other`,
		`"mode":"responses"`: `0/0 null|null`,
		`"mode":"rerank"`:    `0/0 null|null other`,
		// OpenRouter.
		`"context_length":100000,"top_provider":{"max_completion_tokens":9000},"endpoints":["/api/v1/responses"],"reasoning":{"supported_efforts":["high","none"]},"supported_parameters":["reasoning_effort"]`: `100000/9000 null|["high","none"] responses`,
		`"reasoning":{"supported_efforts":null},"supported_parameters":["reasoning","reasoning_effort"]`:                                                                                                        `0/0 null|null`,
		`"reasoning":{},"supported_parameters":["reasoning","tools"]`:                                                                                                                                           `0/0 null|[]`,
		`"supported_parameters":["tools"],"endpoints":[]`:                                                                                                                                                       `0/0 null|[]`,
		`"endpoints":["/api/v1/messages/batches"]`:                                                                                                                                                              `0/0 null|null other`,
		`"endpoints":[{"url":"/v1/messages"}]`:                                                                                                                                                                  `0/0 null|null other`,
		// An entry that can't be read is neither an effort nor a sign that there are none.
		`"reasoning":{"supported_efforts":[]}`:                                            `0/0 null|[]`,
		`"reasoning":{"supported_efforts":[42]}`:                                          `0/0 null|null`,
		`"reasoning":{"supported_efforts":["low",null]}`:                                  `0/0 null|["low"]`,
		`"reasoning":{"supported_efforts":"low"},"supported_parameters":["tools"]`:        `0/0 null|null`,
		`"reasoning":"low","supported_parameters":["tools"]`:                              `0/0 null|null`,
		`"supported_parameters":[42]`:                                                     `0/0 null|null`,
		`"supported_parameters":["tools",{"name":"reasoning_effort"}]`:                    `0/0 null|null`,
		`"supported_endpoints":["/v1/responses",42]`:                                      `0/0 null|null responses`,
		`"capabilities":{"effort":{"low":{"supported":"yes"},"max":{"supported":false}}}`: `0/0 null|null`,
		`"capabilities":{"effort":{"supported":false,"low":{"supported":"no"}}}`:          `0/0 null|[] messages`,
		// vLLM.
		`"max_model_len":32768`: `32768/0 null|null`,
		// Anthropic, and what others make of it.
		`"max_input_tokens":200000,"max_tokens":64000,"capabilities":{"effort":{"high":{"supported":true},"low":{"supported":true},"max":{"supported":false},"supported":true},"thinking":{"supported":true,"types":{"adaptive":{"supported":true}}}}`: `200000/64000 true|["low","high"] messages`,
		`"capabilities":null`:                                                                                         `0/0 null|null`,
		`"capabilities":["thinking","effort"]`:                                                                        `0/0 null|null`,
		`"capabilities":{"thinking":true,"effort":1}`:                                                                 `0/0 null|null`,
		`"capabilities":{"thinking":{"types":["adaptive"]},"effort":null}`:                                            `0/0 null|null`,
		`"capabilities":{"thinking":{"supported":true},"effort":{"supported":true}}`:                                  `0/0 null|null`,
		`"capabilities":{"thinking":{"supported":false},"effort":{"supported":false}}`:                                `0/0 false|[] messages`,
		`"capabilities":{"thinking":{"types":{"adaptive":{"supported":false}}},"effort":{}}`:                          `0/0 false|null messages`,
		`"capabilities":{"effort":{"supported":true,"low":{"supported":false},"max":{"supported":null}}}`:             `0/0 null|[] messages`,
		`"capabilities":{"effort":{"supported":true,"ultra":{"supported":true},"low":{"supported":true},"max":null}}`: `0/0 null|["low","ultra"] messages`,
		`"capabilities":{"thinking":{"supported":"yes"},"effort":{"supported":"yes"}}`:                                `0/0 null|null`,
		`"capabilities":{"effort":{"supported":1,"low":{"supported":"true"},"max":{"supported":true}}}`:               `0/0 null|["max"] messages`,
	} {
		if got := shownModels([]Model{readModel([]byte(`{"id":"loaf",` + entry + `}`))}); got != "loaf "+want {
			t.Errorf("%s\ngot  %s\nwant %s", entry, got, want)
		}
	}
}

// market is a server with a list in one form or the other.
type market struct {
	root, key    string // the header of the key; "" takes both
	plain, other string // the lists; "" is a 404
	asked        []string
}

func (m *market) connection(url string) *Connection {
	c := offline(func(r *http.Request) (*http.Response, error) {
		way := "plain"
		list := m.plain
		if r.Header.Get("Anthropic-Version") != "" {
			way, list = "other", m.other
		}
		m.asked = append(m.asked, way+" "+r.URL.Path)
		resp := respond(strings.NewReader(`{"data":[` + list + `]}`))
		switch {
		case m.key != "" && r.Header.Get(m.key) == "":
			resp.StatusCode = http.StatusUnauthorized
		case r.URL.Path != m.root+"/models" || list == "":
			resp.StatusCode = http.StatusNotFound
		}
		return resp, nil
	})
	c.URL, c.Key, c.Root = url, "k", Roots(url)[0]
	return c
}

// Whatever the user wrote as the address and whichever family the server is of,
// its list is found, and with it how to ask.
func TestList(t *testing.T) {
	const loaf, bun = `{"id":"loaf"}`, `{"id":"loaf","display_name":"A loaf","max_input_tokens":200000,"capabilities":{"effort":{"supported":true,"low":{"supported":true}}}}`
	low := []string{"low"}
	for name, c := range map[string]struct {
		server *market
		url    string
		root   string
		key    connect.KeyForm
		want   connect.Model
	}{
		"plain, with the version":  {&market{root: "/v1", plain: loaf}, "http://oven.example/v1/", "", connect.KeyBearer, connect.Model{ID: "loaf", Name: "loaf"}},
		"plain, without it":        {&market{root: "/v1", plain: loaf}, "http://oven.example", "/v1", connect.KeyBearer, connect.Model{ID: "loaf", Name: "loaf"}},
		"no version at all":        {&market{root: "/api", plain: loaf}, "http://oven.example/api", "", connect.KeyBearer, connect.Model{ID: "loaf", Name: "loaf"}},
		"a gateway's own version":  {&market{root: "/v1/bakery/messages/v1", plain: loaf}, "http://oven.example/v1/bakery/messages", "/v1", connect.KeyBearer, connect.Model{ID: "loaf", Name: "loaf"}},
		"the other family":         {&market{root: "/v1", key: "X-Api-Key", other: bun}, "http://oven.example", "/v1", connect.KeyHeader, connect.Model{ID: "loaf", Name: "A loaf", Limits: connect.Limits{Window: 200_000}, Efforts: low, APIs: []connect.API{connect.Messages}}},
		"both, and one says more":  {&market{root: "/v1", plain: loaf, other: bun}, "http://oven.example", "/v1", connect.KeyBearer, connect.Model{ID: "loaf", Name: "A loaf", Limits: connect.Limits{Window: 200_000}, Efforts: low, APIs: []connect.API{connect.Messages}}},
		"each says something else": {&market{root: "/v1", plain: `{"id":"loaf","supported_endpoints":["/v1/responses"]},{"id":"jam","mode":"embedding"}`, other: bun + `,{"id":"jam"}`}, "http://oven.example", "/v1", connect.KeyBearer, connect.Model{ID: "loaf", Name: "A loaf", Limits: connect.Limits{Window: 200_000}, Efforts: low, APIs: []connect.API{connect.Responses}}},
	} {
		got, err := c.server.connection(c.url).List(t.Context())
		if err != nil || *got.Root != c.root || got.Key != c.key || !reflect.DeepEqual(got.Models, []connect.Model{c.want}) {
			t.Errorf("%s: got %+v, %v\nafter %q", name, got, err, c.server.asked)
		}
	}
}

// Without a list the error is the one that says the most, and a server that
// can't be reached is asked once.
func TestNoList(t *testing.T) {
	wrong := &market{root: "/v1", key: "X-Bread", plain: `{"id":"loaf"}`}
	for name, c := range map[string]struct {
		conn  *Connection
		kind  Kind
		asked int
	}{
		"no list":     {(&market{root: "/v1"}).connection("http://oven.example"), NotFound, 0},
		"a wrong key": {wrong.connection("http://oven.example"), KeyRefused, 0},
		"no server":   {offline(func(*http.Request) (*http.Response, error) { return nil, errors.New("it is gone") }), Unreachable, 0},
	} {
		l, err := c.conn.List(t.Context())
		if e, ok := errors.AsType[*Error](err); !ok || e.Kind != c.kind || l.Models != nil {
			t.Errorf("%s: got %+v, %v", name, l, err)
		}
	}
	if len(wrong.asked) != 4 {
		t.Errorf("asked %q", wrong.asked)
	}
}

// A key that is refused in one header is tried in the other, and a path that isn't
// there behind the other root, if no list has shown the right one. What worked is
// told, and an error is that of the way that got further.
func TestTheOtherWay(t *testing.T) {
	for name, c := range map[string]struct {
		root, key string
		known     bool
		status    int // of a request that is right
		want      string
	}{
		"right at once":           {"/v1", "Authorization", false, 200, ""},
		"the other header":        {"/v1", "X-Api-Key", true, 200, "x-api-key /v1"},
		"and then it is refused":  {"/v1", "X-Api-Key", true, 400, ", refused (400)"},
		"and then it fails":       {"/v1", "X-Api-Key", true, 500, ", server error (500)"},
		"no header":               {"/v1", "X-Bread", true, 200, ", key refused (401)"},
		"the other root":          {"", "Authorization", false, 200, "bearer "},
		"the root is known":       {"", "Authorization", true, 200, ", not found (404)"},
		"there is no such model":  {"/v1", "Authorization", false, 404, ", not found (404)"},
		"nor in the other header": {"/v1", "X-Api-Key", true, 404, ", not found (404)"},
		"both are others":         {"", "X-Api-Key", false, 200, "x-api-key "},
		"and it is refused there": {"", "X-Api-Key", false, 400, ", refused (400)"},
		"no way is right":         {"", "X-Bread", false, 200, ", not found (404)"},
	} {
		conn := offline(func(r *http.Request) (*http.Response, error) {
			resp := respond(strings.NewReader("data: 1\n\n"))
			resp.StatusCode = c.status
			if r.URL.Path != c.root+"/bake" {
				resp.StatusCode = http.StatusNotFound
			} else if r.Header.Get(c.key) == "" {
				resp.StatusCode = http.StatusUnauthorized
			}
			return resp, nil
		})
		conn.Key, conn.Root, conn.RootKnown, conn.KeyForm = "k", "/v1", c.known, connect.KeyBearer
		got := ""
		conn.Learned = func(key connect.KeyForm, root string) { got = string(key) + " " + root }
		events, err := conn.Post(t.Context(), "/bake", http.Header{}, []byte(`{}`))
		if err == nil {
			events.Close()
		} else {
			got += ", " + strings.SplitAfter(err.Error(), ")")[0]
		}
		if got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}

func TestRoots(t *testing.T) {
	for url, want := range map[string]string{
		"https://oven.example": "/v1", "https://oven.example/v1": "", "https://oven.example/v1beta/": "", "https://oven.example/api": "/v1",
		"https://oven.example/v1/team/anthropic": "/v1", "https://oven.example/vat": "/v1",
	} {
		if got := Roots(url); got[0] != want || !slices.Contains(got, "") || len(got) != 2 {
			t.Errorf("%s: got %q", url, got)
		}
	}
}
