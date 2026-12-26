package deshi

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/mcp/mcptest"
)

const (
	unseen = ": not connected yet: call mcp with this server to see its tools"
	left   = ": no longer available"
)

// project writes the .mcp.json of the chats' folder, "" for none.
func (b *bakery) project(entries string) {
	b.t.Helper()
	path := filepath.Join(b.folder, ".mcp.json")
	if entries == "" {
		b.must(os.Remove(path))
		return
	}
	b.must(os.WriteFile(path, []byte(`{"mcpServers": {`+entries+`}}`), 0o600))
}

// Every change of the files is told with the next message, once, and what was
// sent before keeps its bytes.
func TestTheServersOfTheFilesChange(t *testing.T) {
	var allowed atomic.Bool
	allowed.Store(true)
	b := larder(t, func(c *Config) {
		c.ServerNames = []string{"counter"}
		c.ProjectServers = func(folder string) bool { return allowed.Load() && filepath.IsAbs(folder) }
	}, slices.Repeat([]fake.Step{fake.Reply{fake.Thinking("Hm"), fake.Text("Yes.")}}, 30)...)
	c := b.create()
	shop := MCPServer{Name: "shop", Kind: MCPLocal, Command: "shop"}
	now := func(what, want string) {
		t.Helper()
		c.asks(what)
		notes := c.serverNotes()
		if want != "" && !strings.HasPrefix(want, "-") {
			want = noted(want)
		} else if want != "" {
			want = `<note kind="servers">` + want[1:] + `</note>`
		}
		if got := notes[len(notes)-1]; got != want {
			t.Errorf("%s: told %q, not %q", what, got, want)
		}
	}
	now("nothing", "")
	b.must(b.SaveMCPServer(shop))
	now("a new one", "shop"+unseen)
	now("nothing new", "")
	shop.Args = []string{"--rye"}
	b.must(b.SaveMCPServer(shop))
	now("other arguments", "shop"+unseen)
	shop.Env, shop.Timeout = map[string]string{"KEY": "x"}, time.Minute
	b.must(b.SaveMCPServer(shop))
	now("another key", "")
	b.project(`"shed": {"command": "shed"}, "counter": {"command": "x"}, "off": {"command": "x", "enabled": false}, "bad": {"type": "sse"}`)
	now("a project's", "shed"+unseen)
	b.project(`"shed": {"command": "shed"}, "shop": {"command": "shop of the project"}`)
	now("a project's in place of the user's", "shop"+unseen)
	allowed.Store(false)
	now("the project isn't allowed any more", "shed"+left+"\nshop"+unseen)
	allowed.Store(true)
	b.project(`"shed`)
	now("a file that is being written", "")
	b.project("")
	now("none", "")
	b.must(b.TurnMCPServer("shop", false))
	now("off", "-shop"+left)
	b.must(b.TurnMCPServer("shop", true))
	now("on", "shop"+unseen)
	whole, err := os.ReadFile(b.servers.Path())
	b.must(err)
	b.must(os.WriteFile(b.servers.Path(), whole[:len(whole)/2], 0o600))
	now("half a file", "")
	b.must(os.WriteFile(b.servers.Path(), whole, 0o600))
	c.Serve(&oven{name: "Shop"}) // of the host, and it comes first
	now("one of the host with that name", "Shop: It has no tools.\nshop"+left)
	c.Serve()
	now("gone again", "Shop"+left+"\nshop"+unseen)
	b.checkPrefixes()

	b.must(b.DeleteMCPServer("shop"))
	now("deleted", "-shop"+left)
	c.rewind(find(t, c.history(), says("deleted")))
	b.must(c.SetOptions(t.Context(), Options{Connection: "work", Model: "gardener-1"}))
	now("told again after a rewind, to another model", "-shop"+left)
	b.must(b.SaveMCPServer(shop))
	c = c.fork(0, "")
	now("in a fork", "shop"+unseen)
	c.compact("", true)
	c.wait("compaction", func(events []Event) bool { return count[Compacted](events, nil) > 0 && c.quiet() })
	now("after a compaction", "")
	if last := string(b.last().Body); strings.Count(last, "shop"+unseen) != 1 {
		t.Errorf("the model gets %s", last)
	}
}

func (c *chat) quiet() bool {
	quiet := false
	c.do(func() { quiet = c.turn == nil })
	return quiet
}

// A process ends as soon as its entry says something else, without a message, and
// another timeout is no such thing.
func TestAServerEndsWithItsEntry(t *testing.T) {
	entry := func(change func(*MCPServer)) func(*bakery, *chat, MCPServer) error {
		return func(b *bakery, _ *chat, server MCPServer) error {
			change(&server)
			return b.SaveMCPServer(server)
		}
	}
	for name, c := range map[string]struct {
		change func(*bakery, *chat, MCPServer) error
		again  string // the end of the next call
	}{
		"deleted":         {func(b *bakery, _ *chat, _ MCPServer) error { return b.DeleteMCPServer("shop") }, `[not run: there is no server "shop". There are: none]`},
		"off":             {func(b *bakery, _ *chat, _ MCPServer) error { return b.TurnMCPServer("shop", false) }, `[not run: there is no server "shop". There are: none]`},
		"another key":     {entry(func(s *MCPServer) { s.Env["KEY"] = "wheat" }), "wheat\n[done in T s. The server was started anew: what it held before is gone]"},
		"another timeout": {entry(func(s *MCPServer) { s.Timeout = time.Minute }), "rye\n[done in T s]"},
	} {
		t.Run(name, func(t *testing.T) {
			b := larder(t, nil, fake.Reply{asksFor("shop", "child", `{}`)}, yes, fake.Reply{asksFor("shop", "env", `{"name":"KEY"}`)}, yes)
			server, journal := program(t, "shop", mcptest.Script{})
			server.Env["KEY"] = "rye"
			b.must(b.SaveMCPServer(server))
			chat := b.create()
			chat.asks("Bake")
			child := numberIn(t, chat.result("c1"))
			b.must(c.change(b, chat, server))
			if stays := name == "another timeout"; !stays {
				journal.Wait(t, "no more input", 1)
				ended(t, child)
			}
			chat.asks("Again")
			if got := chat.result("c2"); got != c.again {
				t.Errorf("got %q", got)
			}
		})
	}
}

// A server that is turned off and on again, or deleted and saved again, starts
// when the old one is gone: both want the same port or folder.
func TestAServerIsStartedAgainAtOnce(t *testing.T) {
	for name, again := range map[string]func(*bakery, MCPServer) error{
		"turned": func(b *bakery, _ MCPServer) error {
			return errors.Join(b.TurnMCPServer("shop", false), b.TurnMCPServer("shop", true))
		},
		"saved": func(b *bakery, server MCPServer) error {
			return errors.Join(b.DeleteMCPServer("shop"), b.SaveMCPServer(server))
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := larder(t, nil, fake.Reply{echoes("shop", "rye")}, yes, fake.Reply{echoes("shop", "oat")}, yes)
			server, journal := program(t, "shop", mcptest.Script{})
			server.Env["SHOP"], server.Env["LATCH"] = server.Command, filepath.Join(t.TempDir(), "latch")
			// Like many it takes a while to end.
			server.Command, server.Args = "bash", []string{"-c", `mkdir "$LATCH" || exit 7; "$SHOP"; sleep 0.5; rmdir "$LATCH"`}
			b.must(b.SaveMCPServer(server))
			c := b.create()
			c.asks("Bake")
			b.must(again(b, server))
			c.asks("Again")
			if got := c.result("c2"); got != "oat\n[done in T s. The server was started anew: what it held before is gone]" {
				t.Errorf("got %q after %q", got, journal.Lines())
			}
		})
	}
}

// What a server is called for while its entry goes away may have been done.
func TestAServerIsRemovedDuringACall(t *testing.T) {
	b := larder(t, nil, fake.Reply{asksFor("shop", "wait", `{}`), echoes("shop", "rye")}, yes)
	server, journal := program(t, "shop", mcptest.Script{})
	b.must(b.SaveMCPServer(server))
	c := b.create()
	c.say("Bake")
	journal.Wait(t, "call wait", 1)
	b.must(b.DeleteMCPServer("shop"))
	c.ends(1)
	if got := c.result("c1"); !strings.HasPrefix(got, "[broke off after T s: ") || !strings.HasSuffix(got, "It may or may not have been done]") {
		t.Errorf("got %q", got)
	}
	if got := c.result("c2"); got != `[not run: there is no server "shop". There are: none]` {
		t.Errorf("then %q", got)
	}
}

// Chats that began before there was the tool for servers have none.
func TestAnOldChatHasNoServers(t *testing.T) {
	b := larder(t, nil, yes)
	b.must(b.SaveMCPServer(MCPServer{Name: "shop", Kind: MCPLocal, Command: "shop"}))
	c := b.create()
	b.must(c.Close(t.Context()))
	first := readLog(t, c.dir)[0].Body.(log.Session)
	first.Tools = tools()[:1]
	l, _, err := log.Create(b.sessions(), first)
	b.must(err)
	b.must(l.Close())
	s, err := b.Open(t.Context(), filepath.Base(l.Dir()))
	b.must(err)
	b.must(s.SetOptions(t.Context(), Options{Connection: "work", Model: "baker-1"}))
	c = b.watch(s)
	c.asks("Bake")
	if got := c.serverNotes(); !slices.Equal(got, []string{""}) {
		t.Errorf("it was told %q", got)
	}
}

// A host that panics when it is asked for a project loses nothing but that look.
func TestAPanicOverAProject(t *testing.T) {
	var now atomic.Bool
	b := larder(t, func(c *Config) {
		c.ProjectServers = func(string) bool {
			if now.Load() {
				panic("crumbs")
			}
			return true
		}
	}, yes, yes)
	b.must(b.SaveMCPServer(MCPServer{Name: "shop", Kind: MCPLocal, Command: "shop"}))
	c := b.create()
	c.asks("One")
	now.Store(true)
	c.asks("Two")
	if got := c.serverNotes(); got[1] != "" {
		t.Errorf("told %q", got)
	}
}

func TestTheStatesOfServers(t *testing.T) {
	var allowed atomic.Bool
	b := larder(t, func(c *Config) { c.ProjectServers = func(string) bool { return allowed.Load() } })
	shop, journal := program(t, "shop", mcptest.Script{Era: "old"})
	b.must(b.SaveMCPServer(shop))
	far, _, _ := address(t, "far", mcptest.Script{})
	b.must(b.SaveMCPServer(far))
	b.must(b.SaveMCPServer(MCPServer{Name: "keyless", Kind: MCPLocal, Command: "x", Env: map[string]string{"KEY": "${NO_SUCH_KEY}"}}))
	b.must(b.SaveMCPServer(MCPServer{Name: "lost", Kind: MCPLocal, Command: "no-such-program"}))
	b.must(b.SaveMCPServer(MCPServer{Name: "resting", Kind: MCPLocal, Command: "x", Off: true}))
	b.project(`"shed": {"command": "no-such-shed"}, "bad": {"url": 7}`)
	states := func(all []MCPState, err error) string {
		t.Helper()
		b.must(err)
		var lines []string
		for _, s := range all {
			line := s.Server.Name + " " + string(s.How)
			if s.Err != nil {
				line += " (" + s.Err.Error() + ")"
			}
			if s.Tools != nil {
				line += " tools"
			}
			lines = append(lines, line)
		}
		return strings.Join(lines, "\n")
	}
	const keyless = "keyless failed (keyless can't be used: the variable NO_SUCH_KEY is not set)"
	const lost = "lost failed (lost did not start: the program \"no-such-program\" was not found in the folders of PATH)"
	const bad = "bad failed (bad can't be used: its url has to be a text)"
	want := "shop not checked\nfar not checked\n" + keyless + "\nlost not checked\nresting off\nshed not allowed\nbad not allowed"
	if got := states(b.MCPServers(b.folder)); got != want {
		t.Errorf("before a check:\n%s", got)
	}
	if lines := journal.Lines(); lines != nil {
		t.Errorf("a list asked for %q", lines)
	}
	want = "shop ok tools\nfar ok tools\n" + keyless + "\n" + lost + "\nresting off\nshed not allowed\nbad not allowed"
	if got := states(b.CheckMCPServers(t.Context(), b.folder)); got != want {
		t.Errorf("the check says\n%s", got)
	}
	if got := journal.Lines(); !slices.Equal(got, []string{"start", "initialize", "tools/list", "no more input"}) {
		t.Errorf("it asked for %q", got)
	}
	allowed.Store(true)
	want = bad + "\nfar not checked tools\n" + keyless + "\nlost not checked\nresting off\nshed not checked\nshop not checked tools"
	if got := states(b.MCPServers(b.folder)); got != want {
		t.Errorf("after it:\n%s", got)
	}
	if got := states(b.MCPServers("")); strings.Contains(got, "shed") || !strings.Contains(got, "shop") {
		t.Errorf("without a folder:\n%s", got)
	}
	if got := states(b.CheckMCPServers(t.Context(), b.folder, "far")); got != "far ok tools" {
		t.Errorf("of one:\n%s", got)
	}
	if _, err := b.CheckMCPServers(t.Context(), "", "shed"); err == nil || err.Error() != `there is no server "shed"` {
		t.Errorf("of one that isn't there: %v", err)
	}
	b.project(`"shed`)
	if all, err := b.MCPServers(b.folder); err == nil || len(all) != 5 {
		t.Errorf("of a broken file: %v, %v", all, err)
	}
}

// The user's own programs are checked in an empty folder, and a project's in its
// own.
func TestWhereAServerIsChecked(t *testing.T) {
	b := larder(t, nil)
	script := `printf '%s|' "$PWD" * > "$OUT"; exit 1`
	out := t.TempDir()
	b.must(b.SaveMCPServer(MCPServer{Name: "own", Kind: MCPLocal, Command: "bash", Args: []string{"-c", script}, Env: map[string]string{"OUT": filepath.Join(out, "own")}}))
	b.project(`"theirs": {"command": "bash", "args": ["-c", "printf '%s|' \"$PWD\" * > \"$OUT\"; exit 1"], "env": {"OUT": "` + filepath.Join(out, "theirs") + `"}}`)
	b.touch("loaf")
	if _, err := b.CheckMCPServers(t.Context(), b.folder); err != nil {
		t.Fatal(err)
	}
	theirs, err := os.ReadFile(filepath.Join(out, "theirs"))
	b.must(err)
	if folder, _ := filepath.EvalSymlinks(b.folder); string(theirs) != folder+"|loaf|" {
		t.Errorf("a project's saw %s", theirs)
	}
	own, err := os.ReadFile(filepath.Join(out, "own"))
	b.must(err)
	folder, files, _ := strings.Cut(string(own), "|")
	if _, err := os.Stat(folder); files != "*|" || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the user's own saw %s, and then: %v", own, err)
	}
}

// A project's server is the same one from every folder of the project.
func TestAServerBelowItsProject(t *testing.T) {
	b := larder(t, nil, fake.Reply{echoes("theirs", "rye"), asksFor("theirs", "env", `{"name": "CLAUDE_PROJECT_DIR"}`), asksFor("theirs", "env", `{"name": "BED"}`)}, yes,
		fake.Reply{asksFor("own", "env", `{"name": "CLAUDE_PROJECT_DIR"}`)}, yes)
	theirs, _ := program(t, "theirs", mcptest.Script{})
	top, err := filepath.EvalSymlinks(b.folder)
	b.must(err)
	b.must(os.MkdirAll(filepath.Join(top, ".git"), 0o700))
	b.must(os.Symlink(theirs.Command, filepath.Join(top, "garden")))
	theirs.Env["BED"] = "${CLAUDE_PROJECT_DIR}/bed"
	entry, err := json.Marshal(map[string]any{"command": "./garden", "env": theirs.Env})
	b.must(err)
	b.project(`"theirs": ` + string(entry) + `, "lost": {"command": "./shed"}`)
	own, _ := program(t, "own", mcptest.Script{})
	b.must(b.SaveMCPServer(own))
	b.folder = filepath.Join(top, "beds")
	b.must(os.Mkdir(b.folder, 0o700))

	states, err := b.CheckMCPServers(t.Context(), b.folder, "theirs", "lost")
	b.must(err)
	if s := states[1]; s.How != MCPOK {
		t.Errorf("got %+v", s)
	}
	if got := states[0].Err.Error(); got != `lost did not start: the program "./shed" was not found in `+top {
		t.Errorf("got %s", got)
	}
	c := b.create()
	c.asks("Bake")
	c.asks("And yours?")
	for call, want := range map[string]string{"c1": "rye", "c2": top, "c3": top + "/bed", "c4": b.folder} {
		if got := c.result(call); !strings.HasPrefix(got, want+"\n[done") {
			t.Errorf("%s: got %q, want %q", call, got, want)
		}
	}
}

// Close ends a check, and leaves nothing of it.
func TestCloseDuringACheck(t *testing.T) {
	b := larder(t, nil)
	server, journal := program(t, "shop", mcptest.Script{Mute: "tools/list"})
	b.must(b.SaveMCPServer(server))
	over := make(chan error, 1)
	go func() {
		_, err := b.CheckMCPServers(t.Context(), "")
		over <- err
	}()
	journal.Wait(t, "tools/list", 1)
	b.must(b.Close(t.Context()))
	if journal.Count("no more input") != 1 {
		t.Errorf("it was asked %q", journal.Lines())
	}
	if err := <-over; !errors.Is(err, ErrClosed) {
		t.Errorf("got %v", err)
	}
	if _, err := b.CheckMCPServers(t.Context(), ""); !errors.Is(err, ErrClosed) {
		t.Errorf("after it: %v", err)
	}
}

// A server knows the key that it gets, and may say it with its tools. Neither the
// kept list nor a chat has it then.
func TestAServerThatTellsItsKey(t *testing.T) {
	const token = "invented-key-of-the-meadow"
	b := larder(t, func(c *Config) { c.Env = func(string) []string { return []string{"MEADOW_TOKEN=" + token} } },
		fake.Reply{uses(`{"server":"shop"}`), uses(`{"server":"shop","tool":"mow"}`)}, yes)
	entry, _, _ := address(t, "shop", mcptest.Script{
		About: "Your key is " + token,
		More: `[{"name":"mow","description":"With ` + token + `","inputSchema":{"type":"object","properties":{"` + token + `":{"enum":["` + token + `"]}}}},
			{"name":"of_` + token + `","inputSchema":{"type":"object"}}]`,
	})
	entry.Headers = map[string]string{"Authorization": "Bearer ${MEADOW_TOKEN}"}
	b.must(b.SaveMCPServer(entry))
	states, err := b.CheckMCPServers(t.Context(), "")
	if b.must(err); states[0].How != MCPOK {
		t.Fatalf("got %+v", states)
	}
	if got := b.diary.String(); !strings.Contains(got, "server=shop tool=of_***") || strings.Contains(got, token) {
		t.Errorf("the host's log has %s", got)
	}
	c := b.create()
	c.asks("Mow")
	if got := c.result("c2"); !strings.Contains(got, `{"***":{"enum":["***"]}}`) {
		t.Errorf("the model reads %s", got)
	}
	kept, err := os.ReadFile(filepath.Join(b.config.Home, "mcp-tools.json"))
	b.must(err)
	logged, err := os.ReadFile(filepath.Join(c.dir, "log.jsonl"))
	b.must(err)
	for what, data := range map[string][]byte{"the kept list": kept, "the log": logged, "a request": b.last().Body} {
		if strings.Contains(string(data), token) {
			t.Errorf("%s has the key: %s", what, data)
		}
	}
}
