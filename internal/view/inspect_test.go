package view

import (
	"testing"

	"github.com/afrase/deshi/internal/log"
)

func TestInspectOnlyRetainedContent(t *testing.T) {
	var rs []log.Record
	for i, body := range []log.Body{
		log.Session{System: "sample"}, log.Input{Notes: []string{Tag("mcp_servers", nil, "tools"), Tag("skills", nil, "list"), "rye"}, Skill: &log.Skill{File: "rye/SKILL.md"}},
		log.Reply{Calls: []log.Call{{Call: "c1", Command: "echo dough"}}}, log.Result{Call: "c1", Text: "dough detail"},
		log.Shrink{Drop: []log.Drop{{N: 4, Text: "omitted"}}}, log.Input{Text: "taken back"}, log.Rewind{To: 5},
	} {
		rs = append(rs, log.Record{N: int64(i + 1), Body: body})
	}
	_, parts, err := Inspect(rs)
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
	_, parts, err := Inspect(rs)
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

func TestInspectListsAcrossVersions(t *testing.T) {
	old := []string{`<note kind="servers">- oven</note>`, `<note kind="skills">- proof</note>`}
	current := []string{Tag("mcp_servers", nil, "- oven"), Tag("skills", nil, "- proof")}
	for _, c := range []struct {
		session log.Session
		lists   []string
		blocks  int
	}{
		{log.Session{V: 3}, old, 2},
		{log.Session{V: 4}, current, 2},
		{log.Session{V: log.Version, First: &log.First{V: 4}}, current, 2},
		{log.Session{V: log.Version}, current, 1},
	} {
		lists := c.lists
		records := With(nil, c.session, log.Input{Notes: lists})
		req, err := Build(records)
		if err != nil || len(req.Messages[0].Parts) != c.blocks {
			t.Fatalf("request: %+v, %v", req, err)
		}
		_, parts, err := Inspect(records)
		if err != nil || len(parts) != 3 || parts[1].Kind != "mcp" || parts[2].Kind != "skills" || parts[1].Text != lists[0] || parts[2].Text != lists[1] {
			t.Fatalf("inspect: %+v, %v", parts, err)
		}
	}
}
