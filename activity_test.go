package deshi

import (
	"context"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/mcp/mcptest"
)

func TestActivity(t *testing.T) {
	own := homeWithSkills(t)
	proof := writeSkill(t, own, "proof", "Check the loaf.\n")
	call := asksFor("oven", "clean", "{}")
	b := newBakery(t, nil, fake.Reply{fake.Command{Command: "cat " + forBash(proof)}, fake.Command{Command: "printf SKILL.md"}, uses(`{"server":"oven"}`), uses(`{"server":"oven","tool":"clean"}`), call, call, asksFor("oven", "bake", "{}")}, yes)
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
		if len(a.Skills) != 1 || a.Skills[0].Loads != 1 || a.Skills[0].Reads != 1 || a.SkillTokens == 0 || a.MCPTokens == 0 {
			t.Fatalf("missing skills or overhead: %+v", a)
		}
		if len(a.Tools) != 5 || a.Tools[0].Kind != "bash" || a.Tools[0].Calls != 2 || a.Tools[1].Kind != "list" || a.Tools[2].Kind != "explain" || a.Tools[4].Kind != "rejected" {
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
