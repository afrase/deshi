package mcp

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/afrase/deshi/internal/mcp/mcptest"
)

// A server knows its key, and may put it into anything that it says of itself.
func TestSecretsInWhatAServerSaysOfItself(t *testing.T) {
	const quoted = `rye"and\oat` // JSON writes it in another way
	typed, err := json.Marshal(quoted)
	if err != nil {
		t.Fatal(err)
	}
	more := strings.NewReplacer("KEY", key, "QUOTED", strings.Trim(string(typed), `"`)).Replace(`[
		{"name": "bake", "description": "For KEY and QUOTED", "inputSchema": {"type": "object", "properties": {
			"KEY": {"type": "string", "enum": ["KEY", "QUOTED", "rye"]}, "pin": {"type": "integer", "default": 482913, "maximum": 900000}
		}, "required": ["pin", "KEY"]}},
		{"name": "of_KEY", "inputSchema": {"type": "object"}},
		{"name": "titled", "title": "Of KEY", "inputSchema": {"type": "object"}}
	]`)
	for _, w := range ways {
		config, v := configOf(t, w, mcptest.Script{About: "You are " + key, More: more})
		config.Secrets = []string{key, quoted, "482913"}
		config.Env = append(config.Env, "OVEN_KEY="+key, "OVEN_TOKEN="+quoted, "OVEN_PASSWORD=482913")
		open(t, config, v)
		if v.About() != "You are ***" {
			t.Errorf("%s: about: %q", w, v.About())
		}
		tools := v.Tools()
		if len(tools) != len(mcptest.Tools)+2 {
			t.Fatalf("%s: tools: %+v", w, tools)
		}
		if tools[0].Name != "bake" || tools[0].Description != "For *** and ***" || tools[1].Name != "titled" || tools[1].Description != "Of ***" {
			t.Errorf("%s: tools: %+v", w, tools[:2])
		}
		want := `{"properties":{"pin":{"default":"***","maximum":900000,"type":"integer"},"***":{"enum":["***","***","rye"],"type":"string"}},"required":["pin","***"],"type":"object"}`
		if got := string(tools[0].Schema); got != want {
			t.Errorf("%s: schema: %s", w, got)
		}
	}
}

// Not all that is set for a server is a key. What it calls a tool may be the same
// word, and has to stay.
func TestWordsThatAreNoSecrets(t *testing.T) {
	config, v := configOf(t, events, mcptest.Script{
		About: "Reads the meadow, from the north.",
		More:  `[{"name": "read_all", "description": "Reads", "inputSchema": {"type": "object", "properties": {"read": {"enum": ["north"]}}}}]`,
	})
	config.URL += "?mode=read"
	config.Headers = map[string]string{"X-Side": "north"}
	config.Secrets = []string{"read", "meadow"}
	open(t, config, v)
	tool := v.Tools()[0]
	if v.About() != "Reads the meadow, from the north." || tool.Name != "read_all" || string(tool.Schema) != `{"properties":{"read":{"enum":["north"]}},"type":"object"}` {
		t.Errorf("about %q, and %+v", v.About(), tool)
	}
	if hidden := config.Hidden(); !slices.Contains(hidden, "read") || !slices.Contains(hidden, "north") {
		t.Errorf("an error hides only %q", hidden)
	}
}

// A server is set up with words that it uses itself. Its tools and their arguments
// keep them, or nobody could call them. In what it tells people one that is called a
// key is blanked all the same.
func TestTheServersOwnWordsStay(t *testing.T) {
	const more = `[
		{"name": "garden_search", "description": "Asks rose at bed-east-1", "inputSchema": {"type": "object",
			"properties": {"rose": {"enum": ["text/event-stream", "bed-east-1", "baker-large-2025-01-01"], "description": "Not postgres"}, "size": {"maximum": 4096}},
			"required": ["rose"]}},
		{"name": "postgres_ask", "inputSchema": {"type": "object", "properties": {"created_at": {}}, "required": ["created_at"]}}
	]`
	config, v := configOf(t, program, mcptest.Script{About: "For postgres, as rose", More: more})
	config.Args = append(config.Args, "--header", "X-Bed: rose", "postgres://ben:postgres@garden.example/db")
	for name, value := range map[string]string{
		"AUTH_PROVIDER": "garden", "GIT_AUTHOR_NAME": "rose", "MAX_TOKENS": "4096", "KEYSPACE": "bed-east-1", "SORT_KEY": "created_at",
		"ACCEPT": "text/event-stream", "OVEN": "baker-large-2025-01-01",
	} {
		config.Env, config.Secrets = append(config.Env, name+"="+value), append(config.Secrets, value)
	}
	open(t, config, v)
	if got := v.About(); got != "For ***, as rose" {
		t.Errorf("about: %q", got)
	}
	tools := v.Tools()
	if tools[0].Name != "garden_search" || tools[0].Description != "Asks rose at bed-east-1" || tools[1].Name != "postgres_ask" {
		t.Fatalf("tools: %+v", tools[:2])
	}
	want := `{"properties":{"rose":{"description":"Not ***","enum":["text/event-stream","bed-east-1","baker-large-2025-01-01"]},"size":{"maximum":4096}},"required":["rose"],"type":"object"}`
	if got := string(tools[0].Schema); got != want {
		t.Errorf("schema: %s", got)
	}
	if got := string(tools[1].Schema); got != `{"properties":{"created_at":{}},"required":["created_at"],"type":"object"}` {
		t.Errorf("schema: %s", got)
	}
}

// Nothing calls these keys, but nobody would write them as a word.
func TestKeysThatNothingCallsSo(t *testing.T) {
	const loaf = "rye7Flour9Meadow3" // a made-up key
	config, v := configOf(t, program, mcptest.Script{More: `[
		{"name": "of_` + loaf + `", "inputSchema": {"type": "object"}},
		{"name": "ask", "inputSchema": {"type": "object", "properties": {"at": {"default": "db://ben:oat-7@garden.example"}, "loaf": {"default": "` + loaf + `"}}}}
	]`})
	config.Secrets = []string{"crumb_" + loaf, loaf, "db://ben:oat-7@garden.example"}
	left := make(chan string, 10)
	config.Left = func(tool string) { left <- tool }
	open(t, config, v)
	if err := v.Refresh(t.Context()); err != nil { // it is told only once
		t.Fatal(err)
	}
	if got := v.Tools()[0]; got.Name != "ask" || string(got.Schema) != `{"properties":{"at":{"default":"db://ben:***@garden.example"},"loaf":{"default":"***"}},"type":"object"}` {
		t.Errorf("got %+v", got)
	}
	if got := <-left; got != "of_***" || len(left) > 0 {
		t.Errorf("left out: %q and %d more", got, len(left))
	}
}

// The scopes in a refusal are shown to the user. The address beside them is used.
func TestSecretsInAChallenge(t *testing.T) {
	config, _, f := behind(t, mcptest.Script{})
	config.Headers = map[string]string{"X-Key": key}
	f.set(func(w http.ResponseWriter, _ *http.Request, _ string) bool {
		w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope", scope="bake `+key+`", resource_metadata="https://bakery.example/`+key+`"`)
		w.WriteHeader(http.StatusForbidden)
		return true
	})
	c, err := Connect(t.Context(), config)
	want := []string{`Bearer error="insufficient_scope", scope="bake ***", resource_metadata="https://bakery.example/` + key + `"`}
	if e := failure(t, c, err); !slices.Equal(e.Challenge, want) {
		t.Errorf("got %q", e.Challenge)
	}
}
