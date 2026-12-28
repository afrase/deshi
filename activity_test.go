package deshi

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/mcp/mcptest"
)

func TestActivity(t *testing.T) {
	own := homeWithSkills(t)
	proof := writeSkill(t, own, "proof", "Check the loaf.\n")
	glaze := writeSkill(t, own, "glaze", "Glaze the loaf.\n")
	call := asksFor("oven", "clean", "{}")
	b := newBakery(t, nil, fake.Reply{
		fake.Command{Command: "cat " + forBash(proof)},
		fake.Command{Command: "cat " + forBash(glaze)},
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
	check := func(a Activity) {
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

func TestActivityIgnoresOldSkillReads(t *testing.T) {
	var result log.Result
	err := json.Unmarshal([]byte(`{"call":"c1","how":"ended","text":"Flour.","read_skill":{"name":"proof","file":"proof/SKILL.md"}}`), &result)
	if err != nil {
		t.Fatal(err)
	}
	a := activity([]log.Record{
		{Body: log.Input{Skill: &log.Skill{Name: "proof", File: "proof/SKILL.md"}, Notes: []string{"Bake."}}},
		{Body: log.Reply{Calls: []log.Call{{Call: "c1", Tool: log.Bash, Command: "cat proof/SKILL.md"}}}},
		{Body: result},
	})
	if len(a.Skills) != 1 || a.Skills[0].Loads != 1 || a.Skills[0].Tokens != 2 || len(a.Tools) != 1 || a.Tools[0].ResultTokens != 2 {
		t.Fatal("only the explicit load should contribute to skill tokens")
	}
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
