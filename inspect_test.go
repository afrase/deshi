package deshi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

func TestInspectContext(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Command{Command: "echo bread"}}, fake.Reply{fake.Text("ready")}, fake.Reply{fake.Text("summary")})
	b.tellSize(128_000)
	file := filepath.Join(b.folder, "AGENTS.md")
	b.must(os.WriteFile(file, []byte("Add rye"), 0o600))
	c := b.create()
	c.asks("Bake")
	b.must(os.WriteFile(file, []byte("Add oats"), 0o600))
	c.compact("", false)
	c.ends(2)
	after, err := c.Inspect(t.Context(), 0)
	b.must(err)
	if len(after.Compactions) != 1 || after.Categories["summary"] == 0 || after.Categories["results"] != 0 || after.CompactAt != 108_800 {
		t.Fatalf("after: %+v", after)
	}
	cut := after.Compactions[0]
	before, err := c.Inspect(t.Context(), cut.Record-1)
	b.must(err)
	if cut.Before != before.Tokens || after.Tokens != cut.After || len(b.posts()) != 3 {
		t.Fatal("the counts or requests changed")
	}
	var total int64
	var all strings.Builder
	for _, s := range before.Sections {
		total += s.Tokens
		all.WriteString(s.Text)
	}
	for _, s := range before.Sections {
		if want, ok := map[string]string{"user": "Bake", "assistant": "ready", "calls": "echo bread", "results": "echo bread"}[s.Kind]; ok && s.Title != want {
			t.Errorf("%s has the title %q", s.Kind, s.Title)
		}
	}
	text := all.String()
	if total != before.Tokens || !strings.Contains(text, "Add rye") || strings.Contains(text, "Add oats") || !strings.Contains(text, "bread") {
		t.Fatal("wrong context")
	}
	for _, kind := range []string{"system", "tools", "instructions", "user", "calls", "assistant", "results"} {
		if _, ok := before.Categories[kind]; !ok {
			t.Errorf("missing %s", kind)
		}
	}
}

func TestInspectOnlyRetainedContent(t *testing.T) {
	var rs []log.Record
	for i, body := range []log.Body{
		log.Session{System: "sample"}, log.Input{Notes: []string{view.Note("servers", nil, "tools"), view.Note("skills", nil, "list"), "rye"}, Skill: &log.Skill{File: "rye/SKILL.md"}},
		log.Reply{Calls: []log.Call{{Call: "c1", Command: "echo dough"}}}, log.Result{Call: "c1", Text: "dough detail"},
		log.Shrink{Drop: []log.Drop{{N: 4, Text: "omitted"}}}, log.Input{Text: "taken back"}, log.Rewind{To: 5},
	} {
		rs = append(rs, log.Record{N: int64(i + 1), Body: body})
	}
	_, parts, err := view.Inspect(rs)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{}
	for _, s := range parts {
		kinds[s.Kind] = s.Text
	}
	if kinds["results"] != "omitted" || kinds["user"] != "" || kinds["skills"] == "" || kinds["mcp"] == "" || kinds["skill"] != "rye" {
		t.Fatalf("parts: %+v", parts)
	}
}

func TestInspectNamesAServersTool(t *testing.T) {
	var rs []log.Record
	for i, body := range []log.Body{
		log.Session{System: "sample"}, log.Input{Text: "Weigh the\n  rye"},
		log.Reply{Calls: []log.Call{{Call: "c1", Tool: "mcp", Input: []byte(`{"tool":"weigh"}`)}}},
		log.Command{Call: "c1", Server: "pantry", Tool: "weigh"}, log.Result{Call: "c1", Text: "900 g"},
	} {
		rs = append(rs, log.Record{N: int64(i + 1), Body: body})
	}
	_, parts, err := view.Inspect(rs)
	if err != nil {
		t.Fatal(err)
	}
	titles := map[string]string{}
	for _, s := range parts {
		titles[s.Kind] = s.Title
	}
	if titles["user"] != "Weigh the rye" || titles["calls"] != "mcp" || titles["results"] != "pantry weigh" {
		t.Fatalf("titles: %v", titles)
	}
}
