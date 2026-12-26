package mcp

import (
	"testing"

	"github.com/afrase/deshi/internal/mcp/mcptest"
)

// A server knows its key, and may put it into what it says of itself. That goes to
// the model and into files.
func TestSecretsInWhatAServerSaysOfItself(t *testing.T) {
	const (
		quoted = `rye"and\oat"and\barley` // JSON writes it in another way
		id     = "0b9d6c1e-52f7-4c3a-9a7e-1d2f3a4b5c6d"
		more   = `[
			{"name": "bake", "description": "For ` + id + `", "inputSchema": {"type": "object", "properties": {
				"key": {"type": "string", "description": "Not ` + id + `", "default": "` + id + `"},
				"pin": {"anyOf": [{"title": "As ` + id + `", "default": "oat-7"}, {"default": "rye"}]}
			}, "required": ["key"]}},
			{"name": "titled", "title": "Of ` + id + `", "inputSchema": {"type": "object"}}
		]`
	)
	for _, w := range ways {
		config, v := configOf(t, w, mcptest.Script{About: "You are " + id + " and " + quoted, More: more})
		config.Secrets = []string{id, quoted, "oat-7"}
		open(t, config, v)
		if v.About() != "You are *** and ***" {
			t.Errorf("%s: about: %q", w, v.About())
		}
		tools := v.Tools()
		if tools[0].Description != "For ***" || tools[1].Description != "Of ***" {
			t.Errorf("%s: tools: %+v", w, tools[:2])
		}
		want := `{"properties":{"key":{"description":"Not ***","type":"string"},"pin":{"anyOf":[{"title":"As ***"},{"default":"rye"}]}},"required":["key"],"type":"object"}`
		if got := string(tools[0].Schema); got != want {
			t.Errorf("%s: schema: %s", w, got)
		}
	}
}

// A server is set up with words that it uses itself. Its tools and their arguments
// keep them, or nobody could call them, and so does what it says.
func TestTheServersOwnWordsStay(t *testing.T) {
	const (
		about  = "For postgres in the garden."
		schema = `{"properties":{"created_at":{"enum":["text/event-stream","garden"]},"default":{"maximum":4096},"description":{"type":"string"}},"required":["created_at"],"type":"object"}`
	)
	config, v := configOf(t, program, mcptest.Script{
		About: about, More: `[{"name": "postgres_ask", "description": "Asks postgres", "inputSchema": ` + schema + `}]`,
	})
	config.Args = append(config.Args, "postgres://ben:postgres@garden.example/db")
	config.Secrets = []string{"garden", "4096", "created_at", "text/event-stream"}
	open(t, config, v)
	if tool := v.Tools()[0]; v.About() != about || tool.Name != "postgres_ask" || tool.Description != "Asks postgres" || string(tool.Schema) != schema {
		t.Errorf("about %q, and %+v", v.About(), tool)
	}
}
