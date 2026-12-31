package engine

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/mcp/mcptest"
)

// program is an entry for a server that runs as a process and writes down what
// it is asked.
func program(t *testing.T, name string, script mcptest.Script) (MCPServer, *mcptest.Journal) {
	t.Helper()
	journal := mcptest.NewJournal(t)
	script.Journal = journal.Address
	path, env := script.Command(t)
	server := MCPServer{Name: name, Kind: MCPLocal, Command: path, Env: map[string]string{}}
	for _, e := range env {
		variable, value, _ := strings.Cut(e, "=")
		server.Env[variable] = value
	}
	return server, journal
}

// address is an entry for a server behind an address.
func address(t *testing.T, name string, script mcptest.Script) (MCPServer, *mcptest.Server, *mcptest.Journal) {
	t.Helper()
	journal := mcptest.NewJournal(t)
	server := mcptest.NewServer(script, journal)
	return MCPServer{Name: name, Kind: MCPRemote, URL: serve(t, server)}, server, journal
}

func serve(t *testing.T, handler http.Handler) string {
	t.Helper()
	// The client can reopen its notification stream between closing the
	// connections and stopping the listener. End even late streams when
	// the test returns, before cleanup waits for their handlers.
	ctx := t.Context()
	web := httptest.NewUnstartedServer(handler)
	web.Config.BaseContext = func(net.Listener) context.Context { return ctx }
	web.Start()
	t.Cleanup(func() {
		web.CloseClientConnections()
		web.Close()
	})
	return web.URL + "/mcp"
}

// larder is a bakery whose clock stands, since no limit of a call is to be over
// at once.
func larder(t *testing.T, change func(*Config), script ...fake.Step) *bakery {
	t.Helper()
	b := newBakery(t, change, script...)
	b.time.stop()
	return b
}

// echoes is a call that has the server say a text.
func echoes(server, text string) fake.Part {
	return uses(fmt.Sprintf(`{"server":%q,"tool":"echo","arguments":{"text":%q}}`, server, text))
}

func asksFor(server, tool, arguments string) fake.Part {
	return uses(fmt.Sprintf(`{"server":%q,"tool":%q,"arguments":%s}`, server, tool, arguments))
}

var yes = fake.Reply{fake.Text("Yes.")}

// result gives the text of a call's result, "" if there is none yet.
func (c *chat) result(call string) string {
	for _, e := range c.events() {
		if r, ok := e.Body.(CommandResult); ok && r.Call == call {
			return took.ReplaceAllString(r.Text, "T s")
		}
	}
	return ""
}

// ended waits until a process is gone. Nobody else tells when that is.
func ended(t *testing.T, pid int) {
	t.Helper()
	for until := time.Now().Add(20 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(until) {
			t.Fatalf("the process %d lives", pid)
		}
	}
}

// numberIn gives the process that the tool child has started.
func numberIn(t *testing.T, text string) int {
	t.Helper()
	first, _, _ := strings.Cut(text, "\n")
	pid, err := strconv.Atoi(first)
	if err != nil {
		t.Fatalf("no process in %q", text)
	}
	return pid
}

// A server starts on the first call, not when a chat opens. Even with a
// cached list, the next chat gets only the name.
func TestAServerOfTheUser(t *testing.T) {
	for _, over := range []MCPKind{MCPLocal, MCPRemote} {
		t.Run(string(over), func(t *testing.T) {
			b := larder(t, nil, yes, fake.Reply{echoes("shop", "rye")}, yes, yes, yes, yes)
			script := mcptest.Script{About: "The shop of the meadow", Era: "old"}
			entry, journal := program(t, "shop", script)
			if over == MCPRemote {
				entry, _, journal = address(t, "shop", script)
			}
			b.must(b.SaveMCPServer(entry))
			c := b.create()
			c.asks("Hello")
			if lines := journal.Lines(); lines != nil {
				t.Errorf("before the first call it was asked %q", lines)
			}
			c.asks("Say rye")
			if got := c.result("c1"); got != "rye\n[done in T s]" {
				t.Errorf("the result is %q", got)
			}
			c.asks("And now?")
			c.asks("Still?")
			notes := c.serverNotes()
			if notes[0] != noted("- shop") || notes[1] != "" || notes[3] != "" {
				t.Errorf("it was told %q", notes)
			}
			if notes[2] != noted("- shop (tools available)") {
				t.Errorf("then it was told %q", notes[2])
			}
			b.checkPrefixes()
			next := b.create()
			next.asks("Hello")
			if got := next.serverNotes(); got[0] != notes[0] {
				t.Errorf("the next chat was told\n%s\nand not\n%s", got[0], notes[0])
			}
			if n := journal.Count("initialize"); n != 1 || journal.Count("echo rye") != 1 {
				t.Errorf("it was asked %q", journal.Lines())
			}
		})
	}
}

// What the tool mcp does with a server of the user.
func TestCallsToAServerOfTheUser(t *testing.T) {
	const started = "command\nresult c1 "
	for name, c := range map[string]struct {
		input  string
		script mcptest.Script
		want   string // the result
		calls  string // what of a call reached the server
	}{
		"an explanation":     {`{"server":"shop","tool":"count"}`, mcptest.Script{}, "result c1 ended shop: count\nIt does count.\nIt takes no arguments.\nCall it with `arguments` {}.", ""},
		"nothing is missing": {`{"server":"shop","tool":"echo","arguments":{}}`, mcptest.Script{}, "result c1 not run shop: echo\n", ""},
		"no such tool":       {`{"server":"shop","tool":"slice","arguments":{}}`, mcptest.Script{}, `result c1 not run [not run: shop has no tool "slice". It has: ask, child, `, ""},
		"it fails":           {`{"server":"shop","tool":"fail","arguments":{}}`, mcptest.Script{}, started + "ended the oven is cold\n[the tool reported an error, T s]", "fail"},
		"bad arguments":      {`{"server":"shop","tool":"refuse","arguments":{}}`, mcptest.Script{}, started + "ended loaves has to be a number\nshop: refuse\nIt does refuse.\nIt takes no arguments.\n[the tool reported an error, T s]", "refuse"},
		"it dies": {
			`{"server":"shop","tool":"die","arguments":{}}`, mcptest.Script{},
			started + "unknown [broke off after T s: it ended with exit code 3. It last wrote: the oven is on fire. It may or may not have been done]", "die",
		},
		"it doesn't start": {`{"server":"shop"}`, mcptest.Script{Exit: 4, Weep: "no flour"}, "result c1 not run [not run: shop did not start: it ended with exit code 4. It last wrote: no flour]", ""},
		"only data":        {`{"server":"shop","tool":"data","arguments":{}}`, mcptest.Script{}, started + `ended {"kind":"<rye>","loaves":9007199254740993}` + "\n[done in T s]", "data"},
		"pictures": {
			`{"server":"shop","tool":"pictures","arguments":{}}`, mcptest.Script{},
			started + "ended a loaf\nrecipe: file:///recipe.txt (how it is made)\nnote:1:\nmore salt\n[image: ", "pictures",
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := larder(t, nil, fake.Reply{fake.Thinking("Hm"), uses(c.input)}, yes, yes)
			entry, journal := program(t, "shop", c.script)
			b.must(b.SaveMCPServer(entry))
			chat := b.create()
			chat.asks("Bake")
			chat.asks("And now?")
			b.checkPrefixes()
			got := told(chat.closeAndCompare())
			if _, after, _ := strings.Cut(got, "reply tool_use\n"); !strings.HasPrefix(after, c.want) {
				t.Errorf("got\n%s\nwant\n%s", after, c.want)
			}
			var reached []string
			for _, line := range journal.Lines() {
				if tool, ok := strings.CutPrefix(line, "call "); ok {
					reached = append(reached, tool)
				}
			}
			if strings.Join(reached, " ") != c.calls {
				t.Errorf("the server was called for %q", reached)
			}
		})
	}
}

// A tool that is new since the server was last asked can be used at once, with
// and without a word of the server.
func TestAToolThatAppears(t *testing.T) {
	for _, quiet := range []bool{false, true} {
		b := larder(t, nil,
			fake.Reply{asksFor("shop", "grow", fmt.Sprintf(`{"quiet":%v}`, quiet)), uses(`{"server":"shop","tool":"extra_1"}`)}, yes, yes)
		entry, _ := program(t, "shop", mcptest.Script{})
		b.must(b.SaveMCPServer(entry))
		c := b.create()
		c.asks("Grow")
		if got := c.result("c2"); !strings.HasPrefix(got, "shop: extra_1\nOne more\n") {
			t.Errorf("quiet=%v: got %q", quiet, got)
		}
		c.asks("And now?")
		if got := c.serverNotes()[1]; got != noted("- shop (tools available)") {
			t.Errorf("quiet=%v: told %q", quiet, got)
		}
	}
}

// No call reaches a server twice, whatever breaks, and what the model reads says
// if it may have been done.
func TestNeverTwice(t *testing.T) {
	const maybe = "It may or may not have been done]"
	t.Run("the connection breaks", func(t *testing.T) {
		b := larder(t, nil, fake.Reply{asksFor("shop", "die", `{}`), echoes("shop", "rye")}, yes)
		entry, _, journal := address(t, "shop", mcptest.Script{})
		b.must(b.SaveMCPServer(entry))
		c := b.create()
		c.asks("Bake")
		if got := c.result("c1"); !strings.HasSuffix(got, maybe) || journal.Count("call die") != 1 || journal.Count("echo rye") != 1 {
			t.Errorf("got %q, and the server was asked %q", got, journal.Lines())
		}
	})
	t.Run("a Stop", func(t *testing.T) {
		b := larder(t, nil, fake.Reply{asksFor("shop", "wait", `{}`), echoes("shop", "rye")}, fake.Reply{asksFor("shop", "count", `{}`)}, yes)
		entry, journal := program(t, "shop", mcptest.Script{})
		b.must(b.SaveMCPServer(entry))
		c := b.create()
		c.say("Bake")
		journal.Wait(t, "call wait", 1)
		b.must(c.Stop(t.Context()))
		journal.Wait(t, "cancelled wait", 1)
		c.asks("Count") // it still answers, so it is the same one
		if got := c.result("c1"); !strings.HasPrefix(got, "[stopped by the user") || !strings.HasSuffix(got, maybe) {
			t.Errorf("got %q", got)
		}
		if got := c.result("c3"); got != "2\n[done in T s]" || journal.Count("start") != 1 || journal.Count("echo rye") != 0 {
			t.Errorf("then it says %q, and was asked %q", got, journal.Lines())
		}
	})
	t.Run("a session that is lost", func(t *testing.T) {
		for _, forgetful := range []bool{false, true} {
			b := larder(t, nil, fake.Reply{echoes("shop", "one")}, yes, fake.Reply{echoes("shop", "two"), echoes("shop", "three")}, yes)
			entry, server, journal := address(t, "shop", mcptest.Script{Era: "old", Sessions: true, Forgetful: forgetful})
			b.must(b.SaveMCPServer(entry))
			c := b.create()
			c.asks("Bake")
			server.Forget()
			c.asks("Again")
			if got := c.result("c2"); !strings.HasPrefix(got, "[not run: shop: it answered with HTTP 40") || !strings.HasSuffix(got, "can be made again over a new one]") {
				t.Errorf("got %q", got)
			}
			if got := c.result("c3"); got != "three\n[done in T s. The connection is a new one: what the server held for the one before may be gone]" {
				t.Errorf("then it says %q", got)
			}
			if journal.Count("echo one") != 1 || journal.Count("echo two") != 0 || journal.Count("echo three") != 1 {
				t.Errorf("it was asked %q", journal.Lines())
			}
		}
	})
}

// A server that hangs after a Stop is ended, and the next call starts it anew.
// It has ten seconds to show that it lives.
func TestAServerThatHangs(t *testing.T) {
	b := larder(t, nil, fake.Reply{asksFor("shop", "hang", `{}`)}, fake.Reply{echoes("shop", "rye")}, yes)
	entry, journal := program(t, "shop", mcptest.Script{})
	b.must(b.SaveMCPServer(entry))
	c := b.create()
	c.say("Bake")
	journal.Wait(t, "call hang", 1)
	b.must(c.Stop(t.Context()))
	c.ends(1)
	c.asks("Again")
	if got := c.result("c2"); got != "rye\n[done in T s. The server was started anew: what it held before is gone]" {
		t.Errorf("got %q", got)
	}
	if journal.Count("start") != 2 || journal.Count("call hang") != 1 || journal.Count("echo rye") != 1 {
		t.Errorf("it was asked %q", journal.Lines())
	}
}

// A server without a sign of life is given up after its own timeout.
func TestTheTimeoutOfAServer(t *testing.T) {
	for timeout, want := range map[time.Duration]time.Duration{0: 5 * time.Minute, 10 * time.Minute: 10 * time.Minute} {
		b := larder(t, nil, fake.Reply{asksFor("shop", "wait", `{}`)}, yes)
		entry, journal := program(t, "shop", mcptest.Script{})
		entry.Timeout = timeout
		b.must(b.SaveMCPServer(entry))
		c := b.create()
		c.say("Bake")
		journal.Wait(t, "call wait", 1)
		// The first wait is that after the look for the tool.
		if waits := b.time.asked(); !slices.Equal(waits, []time.Duration{maxIdle, want, time.Hour}) {
			t.Fatalf("it waits %s", waits)
		}
		b.time.over(0)
		c.ends(1)
		if got := c.result("c1"); got != fmt.Sprintf("[no answer after %d min. It may or may not have been done]", int(want.Minutes())) {
			t.Errorf("got %q", got)
		}
	}
}

// Half an hour after the last use nothing is left of a server, nor of what it
// started. The next call starts it again and says so.
func TestAnIdleServer(t *testing.T) {
	b := larder(t, nil, fake.Reply{asksFor("shop", "child", `{}`)}, yes, fake.Reply{echoes("shop", "rye")}, yes, fake.Reply{echoes("shop", "wheat")}, yes)
	entry, journal := program(t, "shop", mcptest.Script{})
	b.must(b.SaveMCPServer(entry))
	c := b.create()
	c.asks("Bake")
	child := numberIn(t, c.result("c1"))
	if got := len(b.time.pending()); got != 1 {
		t.Fatalf("%d timers pending, want just the idle timer", got)
	}
	if err := syscall.Kill(child, 0); err != nil {
		t.Fatalf("it was ended too early: %v", err)
	}
	b.time.over(0)
	journal.Wait(t, "no more input", 1)
	ended(t, child)
	c.asks("Again")
	if got := c.result("c2"); got != "rye\n[done in T s. The server was started anew: what it held before is gone]" {
		t.Errorf("got %q", got)
	}
	c.asks("And again")
	if got := c.result("c3"); got != "wheat\n[done in T s]" || journal.Count("start") != 2 {
		t.Errorf("got %q after %q", got, journal.Lines())
	}
}

// Close leaves no process, and a chat that is opened again starts its own.
func TestCloseEndsTheServers(t *testing.T) {
	b := larder(t, nil, fake.Reply{asksFor("shop", "child", `{}`)}, yes, fake.Reply{echoes("shop", "rye")}, yes)
	entry, journal := program(t, "shop", mcptest.Script{Stubborn: true})
	b.must(b.SaveMCPServer(entry))
	c := b.create()
	c.asks("Bake")
	child := numberIn(t, c.result("c1"))
	b.must(c.Close(t.Context()))
	if err := syscall.Kill(child, 0); err == nil {
		t.Error("what the server started lives")
	}
	if journal.Count("no more input") != 1 {
		t.Errorf("it was asked %q", journal.Lines())
	}
	s, err := b.Open(t.Context(), c.id)
	b.must(err)
	c = b.watch(s)
	c.asks("Again")
	if got := c.result("c2"); got != "rye\n[done in T s. The server was started anew: what it held before is gone]" {
		t.Errorf("got %q", got)
	}
}

// Nor does it leave one that is just starting.
func TestCloseDuringAStart(t *testing.T) {
	b := larder(t, nil, fake.Reply{uses(`{"server":"shop"}`)})
	entry, journal := program(t, "shop", mcptest.Script{Mute: "initialize"})
	b.must(b.SaveMCPServer(entry))
	c := b.create()
	c.say("Bake")
	journal.Wait(t, "initialize", 1)
	b.must(c.Close(t.Context()))
	if journal.Count("no more input") != 1 {
		t.Errorf("it was asked %q", journal.Lines())
	}
}

// A chat's process is its own, and so is what it knows of the tools: they may
// depend on the folder.
func TestTwoChatsWithOneServer(t *testing.T) {
	b := larder(t, nil, fake.Reply{echoes("shop", "one")}, yes, fake.Reply{echoes("shop", "two")}, yes, yes, yes)
	entry, journal := program(t, "shop", mcptest.Script{})
	b.must(b.SaveMCPServer(entry))
	one, two := b.create(), b.create()
	one.asks("One")
	two.asks("Two")
	one.asks("Well?")
	two.asks("Well?")
	if n := journal.Count("start"); n != 2 {
		t.Errorf("it was started %d times", n)
	}
	b.server.Add(fake.Reply{asksFor("shop", "grow", `{"quiet":true}`), uses(`{"server":"shop","tool":"extra_1"}`)}, yes, yes, yes, yes, yes)
	one.asks("Grow")
	one.asks("And now?")
	two.asks("And now?")
	last := func(c *chat) string {
		notes := c.serverNotes()
		return notes[len(notes)-1]
	}
	if got := last(one); got != noted("- shop (tools changed)") {
		t.Errorf("the one was told %q", got)
	}
	if got := last(two); got != "" {
		t.Errorf("the other was told %q", got)
	}
	// Nor when it is opened again, and has nothing but the kept list.
	b.must(two.Close(t.Context()))
	s, err := b.Open(t.Context(), two.id)
	b.must(err)
	two = b.watch(s)
	two.asks("Well?")
	if got := last(two); got != "" {
		t.Errorf("opened again it was told %q", got)
	}
	// A new one has never heard of the server.
	three := b.create()
	three.asks("Hello")
	if got := last(three); got != noted("- shop") {
		t.Errorf("the third was told %q", got)
	}
}

// A server that wants a sign-in says so with its name, and nothing was done.
func TestAServerWantsASignIn(t *testing.T) {
	wants := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="https://shop.example/"`)
		http.Error(w, "who is "+r.Header.Get("Authorization")+"?", http.StatusUnauthorized)
	})
	b := larder(t, func(c *Config) {
		c.Env = func(string) []string { return append(os.Environ(), "SHOP_KEY="+secret) }
	}, fake.Reply{echoes("shop", "rye"), echoes("shut", "rye")}, yes)
	b.must(b.SaveMCPServer(MCPServer{Name: "shop", Kind: MCPRemote, URL: serve(t, wants)}))
	b.must(b.SaveMCPServer(MCPServer{Name: "shut", Kind: MCPRemote, URL: serve(t, wants), Headers: map[string]string{"authorization": "Bearer ${SHOP_KEY}"}}))
	c := b.create()
	c.asks("Bake")
	if got := c.result("c1"); got != "[not run: shop needs a sign-in. It says: who is ?]" {
		t.Errorf("got %q", got)
	}
	if got := c.result("c2"); got != "[not run: shut did not take the key in its headers (HTTP 401). It says: who is ***?]" {
		t.Errorf("with a key: %q", got)
	}
	states, err := b.CheckMCPServers(t.Context(), "")
	b.must(err)
	wrong, ok := errors.AsType[*SignInError](states[0].Err)
	if states[0].How != MCPNeedsSignIn || !ok || wrong.Server != "shop" || states[1].How != MCPFailed {
		t.Errorf("got %+v", states)
	}
}

// After a SIGKILL nobody ends a server. One that heeds the end of its input is
// gone all the same, and its call isn't made again.
func TestTheProgramOfAServerCrashes(t *testing.T) {
	folder, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b := larder(t, func(c *Config) { c.Home = filepath.Join(folder, "home") }, fake.Reply{asksFor("shop", "wait", `{}`), echoes("shop", "rye")}, yes)
	entry, journal := program(t, "shop", mcptest.Script{})
	b.must(b.SaveMCPServer(entry))
	b.tellKey("OVEN_KEY")
	id, crash, _ := b.crashes(folder, "command")
	journal.Wait(t, "call wait", 1)
	crash()
	journal.Wait(t, "no more input", 1)
	s, err := b.Open(t.Context(), id)
	b.must(err)
	c := b.watch(s)
	c.asks("What now?")
	got := told(c.closeAndCompare())
	want := "command\nresult c1 unknown [cut off when the program restarted. It may or may not have finished. Check before you run it again]\nresult c2 not run [not run: the program was closed]\nend interrupted\n"
	if !strings.Contains(got, want) || journal.Count("call wait") != 1 || journal.Count("echo rye") != 0 {
		t.Errorf("got\n%s\nand it was asked %q", got, journal.Lines())
	}
}

// No key of a server gets to where it can be read, whatever the server does with
// it when it fails.
func TestTheKeysOfServers(t *testing.T) {
	const typed = "loaf-" + "0123456789"
	shut := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "the key "+r.Header.Get("X-Shop-Key")+" of "+r.URL.String()+" is no good", http.StatusForbidden)
	})
	b := larder(t, func(c *Config) {
		c.Env = func(string) []string { return append(os.Environ(), "SHOP_KEY="+secret) }
	}, fake.Reply{echoes("shut", "rye"), echoes("weeps", "rye"), asksFor("dies", "die", `{}`), asksFor("dies", "fail", `{}`)}, yes, yes)
	weeps, _ := program(t, "weeps", mcptest.Script{Exit: 2, Weep: "no " + secret + " and no " + typed})
	weeps.Env["KEY"], weeps.Env["TYPED"] = "${SHOP_KEY}", typed
	dies, _ := program(t, "dies", mcptest.Script{Weep: secret + " " + typed})
	dies.Args = []string{"--header", "X-Shop-Key: " + typed}
	dies.Env["KEY"] = "${SHOP_KEY}"
	b.must(b.SaveMCPServer(MCPServer{Name: "shut", Kind: MCPRemote, URL: strings.TrimSuffix(serve(t, shut), "/mcp") + "/s/" + typed + "/mcp?key=" + typed, Headers: map[string]string{"X-Shop-Key": "${SHOP_KEY}"}}))
	b.must(b.SaveMCPServer(weeps))
	b.must(b.SaveMCPServer(dies))
	c := b.create()
	c.asks("Bake")
	states, err := b.CheckMCPServers(t.Context(), "")
	b.must(err)
	var seen strings.Builder
	for _, state := range states {
		_, _ = fmt.Fprintln(&seen, state.How, state.Err)
	}
	c.asks("And now?")
	events := c.closeAndCompare()
	_, _ = fmt.Fprintf(&seen, "%+v\n%s\n", events, b.diary)
	for _, r := range b.posts() {
		seen.Write(r.Body)
	}
	b.must(filepath.WalkDir(b.config.Home, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || path == b.servers.Path() {
			return err
		}
		data, err := os.ReadFile(path) //nolint:gosec // nobody else is in the test's folder
		_, _ = fmt.Fprintf(&seen, "%s\n%s\n", path, data)
		return err
	}))
	for _, key := range []string{secret, typed} {
		if at := strings.Index(seen.String(), key); at >= 0 {
			t.Errorf("a key is in ...%s", seen.String()[max(0, at-200):at])
		}
	}
	if n := strings.Count(seen.String(), "***"); n < 6 { // else the servers said nothing of them
		t.Errorf("only %d were taken out", n)
	}
	info, err := os.Stat(b.servers.Path())
	b.must(err)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("the file has the mode %v", info.Mode())
	}
}

// A file that is no picture is named as the server names it.
func TestTheFilesOfAServer(t *testing.T) {
	b := larder(t, nil, fake.Reply{asksFor("shop", "pictures", `{}`)}, yes)
	entry, _ := program(t, "shop", mcptest.Script{})
	b.must(b.SaveMCPServer(entry))
	c := b.create()
	c.asks("Look")
	got := hash.ReplaceAllString(c.result("c1"), "img/H")
	for _, line := range []string{
		`[image: "$DESHI_CHAT/img/H.png", shown below]`, `[file: "$DESHI_CHAT/img/H.wav", audio/wav]`,
		`[file: "$DESHI_CHAT/img/H.pdf", application/pdf, garden://plan.pdf]`,
	} {
		if !strings.Contains(got, line+"\n") {
			t.Errorf("%s is not in\n%s", line, got)
		}
	}
}

// A connection that was given up over a sign-in ends at once, though nobody may
// need the server again.
func TestAConnectionThatIsGivenUp(t *testing.T) {
	b := larder(t, nil)
	c := b.create()
	entry, _, _ := address(t, "shop", mcptest.Script{})
	u := newUserServer(c.Session, entry, "")
	defer u.close()
	_, err := u.reach(t.Context(), "")
	b.must(err)
	conn := u.current()
	u.retire(conn)
	select {
	case <-conn.Ended():
	case <-time.After(20 * time.Second):
		t.Error("it is still there")
	}
}

// A call has no limit before the server can have got it: what it would say of
// such a call would be wrong.
func TestACallThatWaitsForAStart(t *testing.T) {
	b := larder(t, nil)
	c := b.create()
	entry, journal := program(t, "shop", mcptest.Script{Mute: "initialize"})
	u := newUserServer(c.Session, entry, "")
	defer u.close()
	ctx, cancel := context.WithCancel(t.Context())
	failed := make(chan error, 1)
	go func() {
		_, err := u.Call(ctx, "echo", []byte(`{}`))
		failed <- err
	}()
	journal.Wait(t, "initialize", 1)
	if waits := b.time.asked(); len(waits) > 0 {
		t.Errorf("it waits %s", waits)
	}
	cancel()
	if _, ok := errors.AsType[notRunError](<-failed); !ok {
		t.Error("it may have been done")
	}
}

// A server that is given up while a call waits for its start is not started.
func TestAServerThatIsGivenUp(t *testing.T) {
	b := larder(t, nil)
	c := b.create()
	entry, journal := program(t, "shop", mcptest.Script{})
	u := newUserServer(c.Session, entry, "")
	u.close()
	_, err := u.Call(t.Context(), "count", []byte(`{}`))
	if _, ok := errors.AsType[notRunError](err); !ok || err.Error() != "shop is no longer available" {
		t.Errorf("got %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := newUserServer(c.Session, entry, "").reach(ctx, ""); err == nil {
		t.Error("it was reached for nobody")
	}
	if lines := journal.Lines(); lines != nil {
		t.Errorf("it was asked %q", lines)
	}
}

func TestAnIdleTimerAlreadyFiring(t *testing.T) {
	b := larder(t, nil, fake.Reply{echoes("shop", "one")}, yes, fake.Reply{echoes("shop", "two")}, yes)
	entry, journal := program(t, "shop", mcptest.Script{})
	b.must(b.SaveMCPServer(entry))
	c := b.create()
	c.asks("Bake")
	u, ok := c.serving()[0].ToolServer.(*userServer)
	if !ok {
		t.Fatal("no user server")
	}
	first := b.time.pending()[0]
	done := u.use()
	if len(b.time.pending()) != 0 {
		t.Fatal("the timer is still running during use")
	}
	done()
	if timers := b.time.pending(); len(timers) != 1 || timers[0] != first {
		t.Fatal("the idle timer was not reset")
	}
	late := b.time.take(0)
	done = u.use()
	done()
	late() // a new idle period has already begun
	c.asks("Again")
	if journal.Count("start") != 1 || journal.Count("echo two") != 1 {
		t.Errorf("the server was asked %q", journal.Lines())
	}
	b.must(c.Close(t.Context()))
	if n := len(b.time.pending()); n != 0 {
		t.Errorf("close left %d timers", n)
	}
}
