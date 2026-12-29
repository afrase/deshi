package engine

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/mcp/mcptest"
)

// entryOf is a server's entry as JSON.
func entryOf(t *testing.T, server MCPServer) json.RawMessage {
	t.Helper()
	entry := map[string]any{"command": server.Command, "env": server.Env}
	if server.Kind == MCPRemote {
		entry = map[string]any{"url": server.URL}
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func (b *bakery) shopIn(folder string) MCPState {
	b.t.Helper()
	all, err := b.MCPServers(folder)
	b.must(err)
	for _, s := range all {
		if s.Server.Name == "shop" {
			return s
		}
	}
	b.t.Fatalf("there is no shop in %+v", all)
	return MCPState{}
}

// Whatever changes in a project's servers reaches a chat below it that is open.
func TestAProjectsServersChange(t *testing.T) {
	const none = `[not run: there is no server "shop". There are: none]`
	call := fake.Reply{asksFor("shop", "child", `{}`)}
	b := larder(t, nil, call, yes, fake.Reply{echoes("shop", "rye")}, yes, call, yes, fake.Reply{echoes("shop", "oat")}, yes)
	top, err := filepath.EvalSymlinks(b.folder)
	b.must(err)
	b.must(os.MkdirAll(filepath.Join(top, ".git"), 0o700))
	b.folder = filepath.Join(top, "beds")
	b.must(os.Mkdir(b.folder, 0o700))
	c := b.create()
	shop, journal := program(t, "shop", mcptest.Script{})
	b.must(b.SaveProjectMCPEntry(b.folder, "shop", entryOf(t, shop)))
	file := filepath.Join(top, ".mcp.json")
	shared, err := os.ReadFile(file)
	b.must(err)
	// One of the user's own never takes its place.
	b.must(b.SaveMCPServer(MCPServer{Name: "shop", Kind: MCPLocal, Command: "no-such-shop"}))
	c.asks("Bake")
	child := numberIn(t, c.result("c1"))
	if s := b.shopIn(b.folder); s.How != MCPNotChecked || !s.Project || s.Server.Source != file {
		t.Errorf("got %+v", s)
	}
	if s := b.shopIn(""); s.Project {
		t.Errorf("got %+v", s)
	}

	b.must(b.TurnProjectMCPServer(b.folder, "shop", false))
	journal.Wait(t, "no more input", 1)
	ended(t, child)
	c.asks("And now?")
	if got := c.result("c2"); got != none {
		t.Errorf("off: %q", got)
	}
	if s := b.shopIn(b.folder); s.How != MCPOff || !s.Server.Off {
		t.Errorf("off: %+v", s)
	}
	starts := journal.Count("start")
	if all, err := b.CheckMCPServers(t.Context(), b.folder); err != nil || len(all) != 1 || all[0].How != MCPOff || journal.Count("start") != starts {
		t.Errorf("the check says %+v, %v", all, err)
	}
	if now, err := os.ReadFile(file); err != nil || !bytes.Equal(now, shared) {
		t.Errorf("the project's file is now %s, %v", now, err)
	}

	b.must(b.TurnProjectMCPServer(b.folder, "shop", true))
	c.asks("Again")
	child = numberIn(t, c.result("c3"))
	b.must(b.DeleteMCPServer("shop"))
	b.must(b.DeleteProjectMCPServer(b.folder, "shop"))
	journal.Wait(t, "no more input", 2)
	ended(t, child)
	c.asks("At last?")
	if got := c.result("c4"); got != none {
		t.Errorf("deleted: %q", got)
	}
}

// A host looks at a project's servers to say if they may be used.
func TestAHostLooksBeforeItAllows(t *testing.T) {
	var h atomic.Pointer[Harness]
	b := larder(t, func(c *Config) {
		c.ProjectServers = func(folder string) bool {
			all, _ := h.Load().ProjectMCPServers(folder)
			return len(all) == 1 && strings.Contains(string(all[0].Entry()), `"timeout": 60000`)
		}
	})
	h.Store(b.Harness)
	b.must(b.SaveProjectMCPEntry(b.folder, "shop", json.RawMessage(`{"url": "https://shop.example/mcp"}`)))
	b.must(b.TurnProjectMCPServer(b.folder, "shop", false))
	if s := b.shopIn(b.folder); s.How != MCPNotAllowed || !s.Server.Off {
		t.Errorf("got %+v", s)
	}
	err := b.SignIn(t.Context(), b.folder, "shop", func(string) error {
		t.Error("a browser is opened")
		return nil
	})
	if err == nil || err.Error() != "shop is a server of the project, and those are not allowed" {
		t.Errorf("got %v", err)
	}
	b.must(b.SaveProjectMCPEntry(b.folder, "shop", json.RawMessage(`{"url": "https://shop.example/mcp", "timeout": 60000}`)))
	if s := b.shopIn(b.folder); s.How != MCPOff {
		t.Errorf("then %+v", s)
	}

	// What the user has turned off is in a file that can't be read now.
	b.must(os.WriteFile(b.servers.Path(), []byte(`{"mcpServers`), 0o600))
	all, err := b.CheckMCPServers(t.Context(), b.folder)
	if err == nil || strings.Count(err.Error(), "can't be read") != 1 {
		t.Errorf("got %v", err)
	}
	if len(all) != 1 || all[0].How != MCPFailed || !strings.HasPrefix(all[0].Err.Error(), "shop can't be used: nobody knows if you have turned it off: ") {
		t.Errorf("got %+v", all)
	}
}

// A sign-in goes with the entry, but one of the user's own keeps it.
func TestTheSignInToAProjectsServer(t *testing.T) {
	var allowed atomic.Bool
	allowed.Store(true)
	b := larder(t, func(c *Config) { c.ProjectServers = func(string) bool { return allowed.Load() } })
	shop, _, _ := guarded(t, "shop", mcptest.Rules{})
	moved, _, _ := guarded(t, "shop", mcptest.Rules{})
	signed := func(what string, want bool) {
		t.Helper()
		if s := b.shopIn(b.folder); s.SignedIn != want {
			t.Errorf("%s: %+v", what, s)
		}
	}
	save := func(server MCPServer) {
		t.Helper()
		b.must(b.SaveProjectMCPEntry(b.folder, "shop", entryOf(t, server)))
	}
	save(shop)
	b.must(b.SignIn(t.Context(), b.folder, "shop", browser))
	signed("after it", true)
	b.must(b.TurnProjectMCPServer(b.folder, "shop", false))
	save(shop)
	b.must(b.TurnProjectMCPServer(b.folder, "shop", true))
	signed("at the same address", true)
	save(moved)
	signed("at another", false)
	save(shop)
	signed("back again", false)

	b.must(b.SignIn(t.Context(), b.folder, "shop", browser))
	b.must(b.DeleteProjectMCPServer(b.folder, "shop"))
	save(shop)
	signed("after it was deleted", false)

	b.must(b.SignIn(t.Context(), b.folder, "shop", browser))
	b.must(b.SaveMCPServer(shop))
	b.must(b.DeleteProjectMCPServer(b.folder, "shop"))
	signed("of the user's own", true)

	// The same the other way round: it moves to the project.
	save(shop)
	b.must(b.DeleteMCPServer("shop", b.folder))
	signed("moved to the project", true)
	b.must(b.SaveMCPServer(shop))
	allowed.Store(false)
	b.must(b.DeleteMCPServer("shop", b.folder))
	allowed.Store(true)
	signed("a project that isn't allowed keeps none", false)
	b.noCrumbs()
}

// As long as nobody knows what the user has turned off, no server of the project is
// called. It isn't ended for that, and the user's own go on.
func TestNobodyKnowsIfAProjectsServerIsOff(t *testing.T) {
	for name, broken := range map[string]func(whole string) string{
		"half a file": func(whole string) string { return whole[:len(whole)/2] },
		"a wrong form": func(whole string) string {
			return strings.TrimSuffix(strings.TrimSpace(whole), "}") + `, "projectServers": []}`
		},
	} {
		t.Run(name, func(t *testing.T) {
			calls := fake.Reply{echoes("shop", "rye"), echoes("own", "oat")}
			b := larder(t, nil, calls, yes, calls, yes, calls, yes)
			shop, journal := program(t, "shop", mcptest.Script{})
			own, _ := program(t, "own", mcptest.Script{})
			b.must(b.SaveMCPServer(own))
			b.must(b.SaveProjectMCPEntry(b.folder, "shop", entryOf(t, shop)))
			c := b.create()
			c.asks("Bake")

			whole, err := os.ReadFile(b.servers.Path())
			b.must(err)
			b.must(os.WriteFile(b.servers.Path(), []byte(broken(string(whole))), 0o600))
			c.asks("Again")
			got := c.result("c3")
			if !strings.HasPrefix(got, "[not run: shop can't be called until it is known again if the user has turned it off: "+b.servers.Path()) {
				t.Errorf("got %q", got)
			}
			if got := c.result("c4"); got != "oat\n[done in T s]" {
				t.Errorf("the user's own: %q", got)
			}
			// With the project's file broken too nobody knows more.
			project, err := os.ReadFile(filepath.Join(b.folder, ".mcp.json"))
			b.must(err)
			b.must(os.WriteFile(filepath.Join(b.folder, ".mcp.json"), project[:9], 0o600))
			c.look(t.Context())
			if err := c.user.barred((*c.user.shown.Load())[1].ToolServer.(*userServer)); err == nil {
				t.Error("it can be called while neither file can be read")
			}

			b.must(os.WriteFile(filepath.Join(b.folder, ".mcp.json"), project, 0o600))
			b.must(os.WriteFile(b.servers.Path(), whole, 0o600))
			c.asks("And now?")
			if got := c.result("c5"); got != "rye\n[done in T s]" { // and not that it was started anew
				t.Errorf("in the end: %q", got)
			}
			if n := journal.Count("start"); n != 1 {
				t.Errorf("it was started %d times", n)
			}
			// The second message tells of their tools, and that is all.
			if notes := c.serverNotes(); strings.Contains(notes[1], left) || notes[2] != "" {
				t.Errorf("the model was told %q", notes)
			}
			b.checkPrefixes()
		})
	}
}

// While the project's file is broken, what the user has turned off by hand in their
// own can't be matched with it.
func TestAProjectsServerIsTurnedOffWhileItsFileIsBroken(t *testing.T) {
	calls := fake.Reply{echoes("shop", "rye"), echoes("own", "oat")}
	b := larder(t, nil, calls, yes, calls, yes, calls, yes)
	shop, journal := program(t, "shop", mcptest.Script{})
	own, _ := program(t, "own", mcptest.Script{})
	b.must(b.SaveMCPServer(own))
	b.must(b.SaveProjectMCPEntry(b.folder, "shop", entryOf(t, shop)))
	b.must(b.TurnProjectMCPServer(b.folder, "shop", false))
	off, err := os.ReadFile(b.servers.Path())
	b.must(err)
	b.must(b.TurnProjectMCPServer(b.folder, "shop", true))
	c := b.create()
	c.asks("Bake")

	file := filepath.Join(b.folder, ".mcp.json")
	whole, err := os.ReadFile(file)
	b.must(err)
	b.must(os.WriteFile(file, append([]byte("<<<<<<< HEAD\n"), whole...), 0o600))
	b.must(os.WriteFile(b.servers.Path(), off, 0o600))
	c.asks("Again")
	if got := c.result("c3"); !strings.HasPrefix(got, "[not run: shop can't be called until it is known again if the user has turned it off: ") || !strings.Contains(got, ".mcp.json can't be read") {
		t.Errorf("got %q", got)
	}
	if got := c.result("c4"); got != "oat\n[done in T s]" {
		t.Errorf("the user's own: %q", got)
	}
	if n := journal.Count("call echo"); n != 1 {
		t.Errorf("it was called %d times", n)
	}

	b.must(os.WriteFile(file, whole, 0o600))
	c.asks("And now?")
	if got := c.result("c5"); !strings.HasPrefix(got, `[not run: there is no server "shop"`) {
		t.Errorf("in the end: %q", got)
	}
}
