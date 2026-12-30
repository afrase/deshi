package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/mcp/mcptest"
	"github.com/afrase/deshi/internal/notes"
	"github.com/afrase/deshi/internal/report"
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

func TestActivity(t *testing.T) {
	own := homeWithSkills(t)
	proof := writeSkill(t, own, "proof", "Check the loaf.\n")
	glaze := writeSkill(t, own, "glaze", "Glaze the loaf.\n")
	call := asksFor("oven", "clean", "{}")
	b := newBakery(t, nil, fake.Reply{
		fake.Command{Command: "cat " + notes.ForBash(proof)},
		fake.Command{Command: "cat " + notes.ForBash(glaze)},
		uses(`{"server":"oven"}`), uses(`{"server":"oven","tool":"clean"}`),
		call, call, asksFor("oven", "bake", "{}"),
	}, yes)
	c := b.create()
	c.Serve(newOven(func(context.Context, string) (ToolResult, error) {
		return ToolResult{Failed: true, Text: strings.Repeat("oven ", 30000)}, nil
	}))
	b.must(c.Send(t.Context(), Prompt{Text: "/proof", Slash: "/proof"}))
	if end := c.ends(1); end.How != "done" {
		t.Fatal(end.How)
	}
	a, err := c.Accounting(t.Context())
	b.must(err)
	check := func(a report.Activity) {
		t.Helper()
		if len(a.Skills) != 1 || a.Skills[0].File != proof || a.Skills[0].Loads != 1 || a.Skills[0].Tokens <= 0 || a.SkillTokens == 0 || a.MCPTokens == 0 {
			t.Fatalf("missing skills or overhead: %+v", a)
		}
		if len(a.Tools) != 5 || a.Tools[0].Kind != "bash" || a.Tools[0].Calls != 2 || a.Tools[0].ResultTokens <= 0 || a.Tools[1].Kind != "list" || a.Tools[2].Kind != "explain" || a.Tools[4].Kind != "rejected" {
			t.Fatal("wrong tool groups")
		}
		if got := a.Tools[3]; got.Kind != "call" || got.Tool != "clean" || got.Calls != 2 || got.Failed != 2 || got.Repeated != 1 || got.Truncated != 2 || got.ResultTokens <= 0 {
			t.Fatalf("wrong calls %+v", got)
		}
	}
	check(a.Activity)
	fork := c.fork(0, "")
	prefix, err := fork.AccountingAt(t.Context(), 1)
	b.must(err)
	if len(prefix.Activity.Tools)+len(prefix.Activity.Skills) != 0 {
		t.Fatal("activity in copied prefix")
	}
	fa, err := fork.Accounting(t.Context())
	b.must(err)
	if len(fa.Activity.Tools)+len(fa.Activity.Skills) != 0 {
		t.Fatal("activity copied to fork")
	}
	c.rewind(find(t, c.events(), func(Input) bool { return true }))
	all, err := b.Spending(t.Context())
	b.must(err)
	check(all.Activity)
}

func TestActivityStartup(t *testing.T) {
	b := larder(t, nil, fake.Reply{echoes("shop", "one"), echoes("shop", "two")}, yes)
	entry, _, _ := address(t, "shop", mcptest.Script{})
	b.must(b.SaveMCPServer(entry))
	c := b.create()
	c.asks("Bake")
	live, err := c.Capabilities(t.Context(), 0)
	b.must(err)
	saved, err := b.Capabilities(t.Context(), c.id)
	b.must(err)
	if len(live.Servers) != 1 || live.Servers[0].State != "connected" || len(saved.Servers) != 1 || saved.Servers[0].State != "cached" || len(saved.Servers[0].Tools) == 0 {
		t.Fatal("expected live and cached tool definitions")
	}
	a, err := c.Accounting(t.Context())
	b.must(err)
	if len(a.Activity.Tools) != 1 || a.Activity.Tools[0].Starts != 1 || a.Activity.Tools[0].Calls != 2 || a.Activity.Tools[0].Repeated != 0 {
		t.Fatal("expected one connection for two calls")
	}
}

func TestCapabilities(t *testing.T) {
	own := homeWithSkills(t)
	b := newBakery(t, nil, yes)
	writeSkill(t, own, "glaze", "Shadowed.")
	writeSkill(t, own, "proof", "---\ndescription: Test a loaf.\ndisable-model-invocation: true\n---\nPrivate body.")
	project := filepath.Join(b.folder, ".agents", "skills")
	writeSkill(t, project, "glaze", "---\ndescription: Brush it.\n---\nPrivate body.")
	b.must(b.SaveMCPServer(MCPServer{Name: "shelf", Kind: MCPLocal, Command: "unused-command", Args: []string{"private-option"}}))
	c := b.create()
	c.Serve(newOven(nil))
	c.asks("Bake")
	report, err := c.Capabilities(t.Context(), 0)
	b.must(err)
	if report.Incomplete || len(report.Native) < 2 || len(report.Skills) != 3 || len(report.Servers) != 2 {
		t.Fatal("inventory incomplete")
	}
	if v := report.Skills; v[0].Display != "name" || v[0].Description != "Brush it." || v[0].Scope != "project" || v[1].State != "shadowed" || v[1].HiddenBy != v[0].File || v[2].State != "manual" || v[2].Display != "unlisted" {
		t.Fatal("incorrect skill visibility")
	}
	if v := report.Servers; v[0].Display != "server" || len(v[0].Tools) != 2 || v[1].State != "not checked" || v[1].Display != "server" {
		t.Fatalf("incorrect MCP visibility %+v", v)
	}
	data, err := json.Marshal(report)
	b.must(err)
	for _, secret := range []string{"unused-command", "private-option", "Private body."} {
		if strings.Contains(string(data), secret) {
			t.Fatal("leaked settings or skill text")
		}
	}
	writeSkill(t, project, "glaze", "New version.")
	now, err := c.Capabilities(t.Context(), report.At)
	b.must(err)
	if now.Skills[0].Display != "changed" {
		t.Error("missed changed definition")
	}
	if _, err := c.Capabilities(t.Context(), report.At+1); err == nil {
		t.Error("accepted nonexistent record")
	}
}

func TestAccountingKeepsRewoundSpendOnlyInParent(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Text("done")}, fake.Reply{fake.Text("again")})
	c := b.create()
	c.asks("bake")
	before, err := c.AccountingAt(t.Context(), find(t, c.events(), func(Input) bool { return true }))
	b.must(err)
	if before.Total.Requests != 0 {
		t.Fatal("included a later request")
	}
	if _, err := c.AccountingAt(t.Context(), -1); err == nil {
		t.Fatal("invalid record accepted")
	}
	f := c.fork(0, "")
	f.asks("cool")
	c.rewind(find(t, c.events(), func(Input) bool { return true }))
	for _, chat := range []*chat{c, f} {
		_, a, err := chat.Snapshot(t.Context())
		b.must(err)
		if a.Total.Requests != 1 || len(a.Turns) != 1 || a.Turns[0].Title != map[bool]string{true: "bake", false: "cool"}[chat == c] || a.Turns[0].Rewound != (chat == c) || a.Turns[0].Attempts[0].Rewound != (chat == c) {
			t.Fatalf("account: %+v", a)
		}
	}
}
