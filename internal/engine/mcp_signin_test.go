package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/keys"
	"github.com/afrase/deshi/internal/mcp/mcptest"
)

// guarded is an entry for a server that wants a sign-in.
func guarded(t *testing.T, name string, rules mcptest.Rules) (MCPServer, *mcptest.Gate, *mcptest.Journal) {
	t.Helper()
	journal := mcptest.NewJournal(t)
	gate := mcptest.NewGate(mcptest.NewServer(mcptest.Script{}, mcptest.NewJournal(t)), journal, rules)
	t.Cleanup(func() {
		if n := journal.Count("a refresh token came twice"); n > 0 {
			t.Errorf("a refresh token was used twice: %q", journal.Lines())
		}
	})
	return MCPServer{Name: name, Kind: MCPRemote, URL: serve(t, gate)}, gate, journal
}

// browser goes to an address as that of a user who says yes.
func browser(address string) error {
	resp, err := http.Get(address) //nolint:gosec // the test's own server
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

func (b *bakery) states() []MCPState {
	b.t.Helper()
	states, err := b.CheckMCPServers(b.t.Context(), "")
	b.must(err)
	return states
}

// noCrumbs checks that nothing that a gate gave away is in what the chats and
// the harness have written, nor in more.
func (b *bakery) noCrumbs(more ...any) {
	b.t.Helper()
	var seen strings.Builder
	_, _ = fmt.Fprintf(&seen, "%+v\n%s\n", more, b.diary)
	for _, r := range b.posts() {
		seen.Write(r.Body)
	}
	b.must(filepath.WalkDir(b.config.Home, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path) //nolint:gosec // nobody else is in the test's folder
		_, _ = fmt.Fprintf(&seen, "%s\n%s\n", path, data)
		return err
	}))
	if at := strings.Index(seen.String(), mcptest.Crumb); at >= 0 {
		b.t.Errorf("a token is in ...%s", seen.String()[max(0, at-200):at])
	}
}

// A chat opens no browser. It says what is missing, and goes on without being
// opened again once the user has signed in.
func TestSignInDuringAChat(t *testing.T) {
	b := larder(
		t, nil,
		fake.Reply{echoes("shop", "rye")}, yes, fake.Reply{echoes("shop", "oat")}, yes,
		fake.Reply{echoes("shop", "spelt")}, yes, fake.Reply{echoes("shop", "corn")}, yes,
	)
	entry, gate, journal := guarded(t, "shop", mcptest.Rules{})
	b.must(b.SaveMCPServer(entry))
	c := b.create()
	c.asks("Bake")
	if got := c.result("c1"); got != "[not run: shop needs a sign-in. It says: nobody knows]" {
		t.Errorf("before it: %q", got)
	}
	if s := b.states()[0]; s.How != MCPNeedsSignIn || s.SignedIn {
		t.Errorf("before it: %+v", s)
	}
	if lines := journal.Lines(); lines != nil {
		t.Errorf("somebody began a sign-in: %q", lines)
	}
	b.must(b.SignIn(t.Context(), "", "shop", browser))
	c.asks("And now?")
	if got := c.result("c2"); !strings.Contains(got, "oat") {
		t.Errorf("after it: %q", got)
	}
	gate.Expire(false) // nobody notices
	c.asks("And later?")
	if got := c.result("c3"); !strings.Contains(got, "spelt") {
		t.Errorf("after a renewal: %q", got)
	}
	if s := b.states()[0]; s.How != MCPOK || !s.SignedIn {
		t.Errorf("after it: %+v", s)
	}
	b.must(b.SignOut(t.Context(), "", "shop"))
	c.asks("At last?")
	if got := c.result("c4"); got != "[not run: shop needs a sign-in. It says: nobody knows]" {
		t.Errorf("after the sign-out: %q", got)
	}
	after := b.states()
	if after[0].How != MCPNeedsSignIn || after[0].SignedIn {
		t.Errorf("after the sign-out: %+v", after)
	}
	if journal.Count("refresh") != 1 || journal.Count("revoke refresh_token") != 1 {
		t.Errorf("it was asked for %q", journal.Lines())
	}
	b.noCrumbs(c.closeAndCompare(), after)
}

// The server may want more for one tool than for others.
func TestAToolThatNeedsMore(t *testing.T) {
	b := larder(t, nil, fake.Reply{asksFor("shop", "count", `{}`)}, yes, fake.Reply{asksFor("shop", "count", `{}`)}, yes)
	entry, _, journal := guarded(t, "shop", mcptest.Rules{More: "sums"})
	b.must(b.SaveMCPServer(entry))
	b.must(b.SignIn(t.Context(), "", "shop", browser))
	c := b.create()
	c.asks("Count")
	if got := c.result("c1"); got != "[not run: shop needs a new sign-in that allows sums]" {
		t.Errorf("got %q", got)
	}
	b.must(b.SignIn(t.Context(), "", "shop", browser))
	c.asks("Again")
	if got := c.result("c2"); strings.Contains(got, "not run") {
		t.Errorf("then %q", got)
	}
	if journal.Count("authorize bread offline_access sums") != 1 {
		t.Errorf("it was asked for %q", journal.Lines())
	}
	b.noCrumbs(c.closeAndCompare())
}

// Two programs with one home never use up one refresh token, and a refusal of it
// is a sign-in that is needed again for both.
func TestTwoHarnessesRenewAtOnce(t *testing.T) {
	b := larder(t, nil)
	entry, gate, journal := guarded(t, "shop", mcptest.Rules{})
	b.must(b.SaveMCPServer(entry))
	b.must(b.SignIn(t.Context(), "", "shop", browser))
	other := bakeryWithKeys(t, b.memory, func(c *Config) { c.Home = b.config.Home })
	other.time.stop()
	both := func(want MCPHow) {
		t.Helper()
		var all sync.WaitGroup
		for range 3 {
			for _, h := range []*bakery{b, other} {
				all.Go(func() {
					states, err := h.CheckMCPServers(t.Context(), "")
					if err != nil || states[0].How != want {
						t.Errorf("got %+v, %v", states, err)
					}
				})
			}
		}
		all.Wait()
	}
	both(MCPOK)
	gate.Expire(false)
	both(MCPOK)
	if n := journal.Count("refresh"); n != 1 {
		t.Errorf("it was renewed %d times", n)
	}
	gate.Expire(true)
	both(MCPNeedsSignIn)
	if n := journal.Count("refresh"); n != 2 {
		t.Errorf("it was renewed %d times", n)
	}
	b.noCrumbs()
	other.noCrumbs()
}

// A token is for one address. With another one the user signs in again, and what
// there was is gone.
func TestTheAddressChanges(t *testing.T) {
	b := larder(t, nil)
	entry, _, _ := guarded(t, "shop", mcptest.Rules{})
	moved, gate, _ := guarded(t, "shop", mcptest.Rules{})
	b.must(b.SaveMCPServer(entry))
	b.must(b.SignIn(t.Context(), "", "shop", browser))
	name, err := b.servers.Account(entry)
	b.must(err)
	if _, err := b.memory.Get(t.Context(), name); err != nil {
		t.Errorf("the key store has %v", err)
	}
	// The file may be changed by hand too, and a way back finds the sign-in.
	raw, err := os.ReadFile(b.servers.Path())
	b.must(err)
	b.must(os.WriteFile(b.servers.Path(), []byte(strings.ReplaceAll(string(raw), entry.URL, moved.URL)), 0o600))
	if s := b.states()[0]; s.How != MCPNeedsSignIn || s.SignedIn {
		t.Errorf("at the other address: %+v", s)
	}
	b.must(os.WriteFile(b.servers.Path(), raw, 0o600))
	if s := b.states()[0]; s.How != MCPOK {
		t.Errorf("back again: %+v", s)
	}
	b.must(b.SaveMCPServer(moved))
	if s := b.states()[0]; s.How != MCPNeedsSignIn {
		t.Errorf("after the change: %+v", s)
	}
	for _, h := range gate.Seen() {
		if h.Get("Authorization") != "" {
			t.Error("the other server got a token")
		}
	}
	if _, err := b.memory.Get(t.Context(), name); !errors.Is(err, keys.ErrNotFound) {
		t.Errorf("the key store still has it: %v", err)
	}
	b.must(b.SignIn(t.Context(), "", "shop", browser))
	b.must(b.DeleteMCPServer("shop"))
	b.must(b.SaveMCPServer(moved))
	if s := b.states()[0]; s.How != MCPNeedsSignIn || s.SignedIn {
		t.Errorf("after it was deleted: %+v", s)
	}
}

// An entry that is saved as JSON is one like any other.
func TestAnEntryIsSaved(t *testing.T) {
	b := larder(t, nil, fake.Reply{echoes("shop", "rye")}, yes)
	entry, _, _ := guarded(t, "shop", mcptest.Rules{})
	moved, _, _ := guarded(t, "shop", mcptest.Rules{})
	b.must(b.SaveMCPServer(entry))
	b.must(b.SignIn(t.Context(), "", "shop", browser))
	c := b.create()
	b.must(b.SaveMCPEntry("shop", json.RawMessage(`{"url": "`+entry.URL+`", "note": 1}`)))
	c.asks("Bake")
	if got := c.result("c1"); !strings.HasPrefix(got, "rye\n") {
		t.Errorf("got %q", got)
	}
	if s := b.states()[0]; s.How != MCPOK || !strings.Contains(string(s.Server.Entry()), `"note": 1`) {
		t.Errorf("got %+v", s)
	}
	b.must(b.SaveMCPEntry("shop", json.RawMessage(`{"url": "`+moved.URL+`"}`)))
	b.must(b.SaveMCPEntry("shop", json.RawMessage(`{"url": "`+entry.URL+`"}`)))
	if s := b.states()[0]; s.How != MCPNeedsSignIn || s.SignedIn {
		t.Errorf("after it was elsewhere: %+v", s)
	}
}

// The sign-in is for the address. What else of the entry needs a variable that this
// program doesn't have changes nothing of it.
func TestASignInWithoutAVariable(t *testing.T) {
	b := larder(t, nil)
	entry, _, journal := guarded(t, "shop", mcptest.Rules{})
	b.must(b.SaveMCPServer(entry))
	b.must(b.SignIn(t.Context(), "", "shop", browser))
	needs := entry
	needs.Headers = map[string]string{"X-Team": "${DESHI_TEST_TEAM}"}
	b.must(b.SaveMCPServer(needs))
	states, err := b.MCPServers("")
	b.must(err)
	if s := states[0]; s.How != MCPFailed || !s.SignedIn {
		t.Errorf("with the variable: %+v", s)
	}
	b.must(b.SaveMCPServer(entry))
	if s := b.states()[0]; s.How != MCPOK {
		t.Errorf("without it: %+v", s)
	}
	b.must(b.SaveMCPServer(needs))
	b.must(b.SignOut(t.Context(), "", "shop"))
	if n := journal.Count("revoke refresh_token"); n != 1 {
		t.Errorf("it was asked %q", journal.Lines())
	}

	b.must(b.SaveMCPServer(entry))
	b.must(b.SignIn(t.Context(), "", "shop", browser))
	b.must(b.SaveMCPServer(needs))
	b.must(b.DeleteMCPServer("shop"))
	b.must(b.SaveMCPServer(entry))
	if s := b.states()[0]; s.How != MCPNeedsSignIn || s.SignedIn {
		t.Errorf("after it was deleted: %+v", s)
	}

	// Of an address nobody knows the sign-in, and the user hears why.
	needs.URL = "${DESHI_TEST_TEAM}/mcp"
	b.must(b.SaveMCPServer(needs))
	if err := b.SignOut(t.Context(), "", "shop"); err == nil || err.Error() != "shop can't be signed out of: the variable DESHI_TEST_TEAM is not set" {
		t.Errorf("got %v", err)
	}
	b.must(b.DeleteMCPServer("shop"))
	if !strings.Contains(b.diary.String(), "the key store still has it") {
		t.Errorf("the log says %q", b.diary)
	}
}

// What stands before a server may want a header, also from a program that was
// started again and has asked the server for nothing yet.
func TestSignOutWithAHeader(t *testing.T) {
	b := larder(t, nil)
	entry, gate, journal := guarded(t, "shop", mcptest.Rules{})
	entry.URL = serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/revoke" && r.Header.Get("X-Team") != "bakers" {
			http.Error(w, "who is that?", http.StatusForbidden)
			return
		}
		gate.ServeHTTP(w, r)
	}))
	entry.Headers = map[string]string{"X-Team": "bakers"}
	b.must(b.SaveMCPServer(entry))
	b.must(b.SignIn(t.Context(), "", "shop", browser))
	other, err := newHarness(b.config, b.memory.Store())
	b.must(err)
	defer func() { b.must(other.Close(context.Background())) }()
	b.must(other.SignOut(t.Context(), "", "shop"))
	if n := journal.Count("revoke refresh_token"); n != 1 {
		t.Errorf("it was asked %q", journal.Lines())
	}
}

func TestNoSignInForThese(t *testing.T) {
	b := larder(t, func(c *Config) {
		c.Env = func(string) []string { return append(os.Environ(), "SHOP_KEY="+secret) }
		c.ProjectServers = func(string) bool { return false }
	})
	entry, gate, journal := guarded(t, "keyed", mcptest.Rules{})
	entry.Headers = map[string]string{"authorization": "Bearer ${SHOP_KEY}"}
	b.must(b.SaveMCPServer(entry))
	open := http.NewServeMux()
	open.Handle("/mcp", mcptest.NewServer(mcptest.Script{}, mcptest.NewJournal(t)))
	free := MCPServer{Name: "free", Kind: MCPRemote, URL: serve(t, open)}
	b.must(b.SaveMCPServer(free))
	hand, _, _ := guarded(t, "hand", mcptest.Rules{NoRegistration: true})
	b.must(b.SaveMCPServer(hand))
	local, _ := program(t, "local", mcptest.Script{})
	b.must(b.SaveMCPServer(local))
	b.project(`"garden": {"url": "https://garden.example/mcp"}`)
	for name, want := range map[string]string{
		"keyed":  "keyed has a header Authorization in its entry",
		"free":   "free lets everybody in",
		"hand":   `the sign-in to hand failed: ` + strings.TrimPrefix(strings.TrimSuffix(hand.URL, "/mcp"), "http://") + ` registers no programs by itself`,
		"local":  "local is a program on this machine",
		"garden": "garden is a server of the project",
		"mill":   `there is no server "mill"`,
	} {
		err := b.SignIn(t.Context(), b.folder, name, func(string) error {
			t.Errorf("a browser is opened for %s", name)
			return nil
		})
		if err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	i := slices.IndexFunc(b.states(), func(s MCPState) bool { return s.Server.Name == "keyed" })
	if s := b.states()[i]; s.How != MCPFailed || s.Err.Error() != "keyed did not take the key in its headers (HTTP 401). It says: nobody knows ***" {
		t.Errorf("got %+v", s)
	}
	for _, h := range gate.Seen() {
		if h.Get("Authorization") != "Bearer "+secret {
			t.Errorf("it got %q", h)
		}
	}
	if lines := journal.Lines(); lines != nil {
		t.Errorf("it was asked for %q", lines)
	}
	b.must(b.SignOut(t.Context(), "", "hand")) // nobody was in, and that is no error
}

// What is before a server may repeat a key of its entry.
func TestASignInShowsNoKey(t *testing.T) {
	b := larder(t, nil)
	gateway := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mcp" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = fmt.Fprintf(w, `{"error": "busy", "error_description": "%s and %s are over their limit"}`, r.Header.Get("X-Gateway-Key"), r.URL.Query().Get("key")) //nolint:gosec // no browser sees it
	})
	b.must(b.SaveMCPServer(MCPServer{
		Name: "shop", Kind: MCPRemote, URL: serve(t, gateway) + "?key=barley", Headers: map[string]string{"X-Gateway-Key": "sunflower"},
	}))
	err := b.SignIn(t.Context(), "", "shop", browser)
	if err == nil || !strings.HasSuffix(err.Error(), "busy: *** and *** are over their limit") {
		t.Errorf("got %v", err)
	}
}

// A server that wants a key says what is wrong with it, and no sign-in would help.
func TestAKeyThatIsNoGood(t *testing.T) {
	b := larder(t, nil, fake.Reply{echoes("shop", "rye")}, yes)
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprintf(w, `{"error": "the key %s%s ran out in May"}`, r.Header.Get("X-Shop-Key"), r.URL.Query().Get("key")) //nolint:gosec // no browser sees it
	})
	shop := MCPServer{Name: "shop", Kind: MCPRemote, URL: serve(t, mux)}
	for _, keyed := range []func(*MCPServer){
		func(s *MCPServer) { s.URL += "?key=barley" },
		func(s *MCPServer) { s.Headers = map[string]string{"X-Shop-Key": "barley"} },
	} {
		entry := shop
		keyed(&entry)
		b.must(b.SaveMCPServer(entry))
		s := b.states()[0]
		wrong, ok := errors.AsType[*SignInError](s.Err)
		if !ok || s.How != MCPNeedsSignIn || !wrong.Keyed || wrong.Said != "the key *** ran out in May" {
			t.Errorf("got %+v", s)
		}
		err := b.SignIn(t.Context(), "", "shop", browser)
		if err == nil || err.Error() != "the sign-in to shop failed: it offers no sign-in. It says: the key *** ran out in May" {
			t.Errorf("the sign-in: %v", err)
		}
	}
	c := b.create()
	c.asks("Bake")
	if got := c.result("c1"); got != "[not run: shop did not take the key in its entry, or needs a sign-in. It says: the key *** ran out in May]" {
		t.Errorf("got %q", got)
	}
}

// Close doesn't wait for a user who went away, and a call with it says so.
func TestCloseEndsASignIn(t *testing.T) {
	b := larder(t, nil)
	entry, _, _ := guarded(t, "shop", mcptest.Rules{})
	b.must(b.SaveMCPServer(entry))
	over := make(chan error, 1)
	opened := make(chan struct{})
	go func() {
		over <- b.SignIn(t.Context(), "", "shop", func(string) error {
			close(opened)
			return nil
		})
	}()
	<-opened
	b.must(b.Close(t.Context()))
	if err := <-over; !errors.Is(err, ErrClosed) {
		t.Errorf("got %v", err)
	}
	if err := b.SignIn(t.Context(), "", "shop", browser); !errors.Is(err, ErrClosed) {
		t.Errorf("after it: %v", err)
	}
}

func TestSignInWithoutAKeyStore(t *testing.T) {
	b := larder(t, nil)
	b.memory.Broken(t)
	entry, _, _ := guarded(t, "shop", mcptest.Rules{})
	b.must(b.SaveMCPServer(entry))
	err := b.SignIn(t.Context(), "", "shop", browser)
	if !errors.Is(err, ErrNotKept) || !strings.HasPrefix(err.Error(), "you are signed in to shop, but it could not be stored") {
		t.Errorf("got %v", err)
	}
	if s := b.states()[0]; s.How != MCPOK || !s.SignedIn {
		t.Errorf("got %+v", s)
	}
	b.noCrumbs(err)
}
