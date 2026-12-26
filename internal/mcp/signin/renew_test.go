package signin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/afrase/deshi/internal/keys"
	"github.com/afrase/deshi/internal/mcp/mcptest"
)

// Many programs with many requests get one new token together, both when the old
// one is refused and when it is about to run out.
func TestManyRenewAtOnce(t *testing.T) {
	for _, early := range []bool{false, true} {
		rules := mcptest.Rules{}
		if early {
			rules.Expires = 3600
		}
		b := newBakery(t, rules)
		programs := make([]*Account, 4)
		for i := range programs {
			programs[i] = b.program(nil)
		}
		must(t, programs[0].SignIn(t.Context(), nil, opens))
		if early {
			must(t, programs[0].change(t.Context(), func(_ context.Context, now grant) (grant, bool, error) {
				if left := time.Until(now.Due); left < 58*time.Minute || left > 59*time.Minute {
					t.Errorf("it is renewed in %s", left)
				}
				now.Due = time.Now().Add(-time.Second)
				return now, true, nil
			}))
		} else {
			b.gate.Expire(false)
		}
		for _, a := range programs {
			a.Load(t.Context())
		}
		before := len(b.gate.Seen())
		var all sync.WaitGroup
		for range 5 {
			for _, a := range programs {
				all.Go(func() {
					if got := b.says(a); got != "200" {
						t.Errorf("early=%v: got %s", early, got)
					}
				})
			}
		}
		all.Wait()
		if n := b.journal.Count("refresh"); n != 1 {
			t.Errorf("early=%v: it was renewed %d times", early, n)
		}
		if n := len(b.gate.Seen()) - before; early && n != 20 {
			t.Errorf("%d requests were sent", n)
		}
	}
}

func TestARefusedRenewal(t *testing.T) {
	for name, c := range map[string]struct {
		status int
		code   string
	}{"the token": {http.StatusBadRequest, "invalid_grant"}, "the client": {http.StatusUnauthorized, "invalid_client"}} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, mcptest.Rules{})
			a := b.program(nil)
			must(t, a.SignIn(t.Context(), nil, opens))
			b.gate.Expire(false)
			b.gate.Change(func(r *mcptest.Rules) { r.Status, r.Error = c.status, c.code })
			for range 2 {
				if got := b.says(a); got != "401" || a.SignedIn() {
					t.Errorf("got %s", got)
				}
			}
			if n := b.journal.Count("refresh"); n != 1 {
				t.Errorf("it was asked %d times", n)
			}
			must(t, a.SignIn(t.Context(), nil, opens))
			if got := b.says(a); got != "200" {
				t.Errorf("after another sign-in: %s", got)
			}
			registered := 0
			for _, line := range b.journal.Lines() {
				if strings.HasPrefix(line, "register") {
					registered++
				}
			}
			if want := map[string]int{"invalid_grant": 1, "invalid_client": 2}[c.code]; registered != want {
				t.Errorf("%d clients were registered: %q", registered, b.journal.Lines())
			}
		})
	}
}

// Only the authorization server itself can say that a sign-in is over, and not
// what answers in its place for a while.
func TestARenewalThatIsHeldUp(t *testing.T) {
	b := newBakery(t, mcptest.Rules{})
	a := b.program(nil)
	must(t, a.SignIn(t.Context(), nil, opens))
	b.gate.Expire(false)
	for _, c := range []struct {
		status int
		code   string
	}{{401, ""}, {400, ""}, {403, ""}, {401, "Unauthorized"}, {429, "invalid_grant"}, {500, "invalid_request"}, {400, "temporarily_unavailable"}} {
		b.gate.Change(func(r *mcptest.Rules) { r.Status, r.Error = c.status, c.code })
		want := fmt.Sprintf("the sign-in could not be renewed: it answered with HTTP %d", c.status)
		if got := b.says(a); !strings.HasPrefix(got, want) || !a.SignedIn() {
			t.Errorf("after %d %s: %s", c.status, c.code, got)
		}
	}
	b.gate.Change(func(r *mcptest.Rules) { r.Status = 0 })
	if got := b.says(a); got != "200" {
		t.Errorf("then it says %s", got)
	}
}

// Fields that nobody needs may look as they like: the tokens beside them come only
// once.
func TestOddAnswers(t *testing.T) {
	b := newBakery(t, mcptest.Rules{Odd: true, Method: byBody})
	a := b.program(nil)
	must(t, a.SignIn(t.Context(), nil, opens))
	for range 2 {
		b.gate.Expire(false)
		if got := b.says(a); got != "200" {
			t.Errorf("got %s", got)
		}
	}
	if got := a.now().Scopes; !slices.Equal(got, []string{"bread", "salt"}) {
		t.Errorf("the scopes are %q", got)
	}
}

// A server that is broken or out of reach signs nobody out.
func TestARenewalThatFails(t *testing.T) {
	b := newBakery(t, mcptest.Rules{Expires: 3600})
	a := b.program(nil)
	must(t, a.SignIn(t.Context(), nil, opens))
	b.gate.Change(func(r *mcptest.Rules) { r.Status = http.StatusServiceUnavailable })
	b.gate.Expire(false)
	if got := b.says(a); !strings.HasPrefix(got, "the sign-in could not be renewed: it answered with HTTP 503") || !a.SignedIn() {
		t.Errorf("got %s", got)
	}
	b.gate.Change(func(r *mcptest.Rules) { r.Status = 0 })
	if got := b.says(a); got != "200" {
		t.Errorf("then it says %s", got)
	}
	// As long as the old token holds nobody notices.
	must(t, a.change(t.Context(), func(_ context.Context, now grant) (grant, bool, error) {
		now.Due = time.Now().Add(-time.Second)
		now.TokenURL = "http://127.0.0.1:1/token"
		return now, true, nil
	}))
	if got := b.says(a); got != "200" {
		t.Errorf("without the authorization server: %s", got)
	}
	b.gate.Expire(false)
	if got := b.says(a); !strings.Contains(got, "127.0.0.1:1 can't be reached") || !a.SignedIn() {
		t.Errorf("without either: %s", got)
	}
}

// What a renewal brings isn't lost if the one who asked for it gives up.
func TestARenewalGoesOn(t *testing.T) {
	b := newBakery(t, mcptest.Rules{})
	asked, go2 := make(chan struct{}), make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" && b.journal.Count("code") > 0 {
			close(asked)
			<-go2
		}
		b.gate.ServeHTTP(w, r)
	}))
	defer slow.Close()
	b.url = slow.URL + "/mcp"
	a := b.program(nil)
	must(t, a.SignIn(t.Context(), nil, opens))
	b.gate.Expire(false)
	ctx, cancel := context.WithCancel(t.Context())
	over := make(chan error, 1)
	go func() {
		_, err := a.renew(ctx, a.now().Access)
		over <- err
	}()
	<-asked
	cancel()
	if err := <-over; !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	close(go2)
	if got := b.says(a); got != "200" {
		t.Errorf("got %s", got)
	}
	if n := b.journal.Count("refresh"); n != 1 {
		t.Errorf("it was renewed %d times", n)
	}
}

// A server that gives no refresh token wants a sign-in when the token is over.
func TestWithoutARefreshToken(t *testing.T) {
	b := newBakery(t, mcptest.Rules{NoRefresh: true, Expires: 1})
	a := b.program(nil)
	must(t, a.SignIn(t.Context(), nil, opens))
	if got := b.says(a); got != "200" {
		t.Errorf("got %s", got)
	}
	b.gate.Expire(false)
	if got := b.says(a); got != "401" {
		t.Errorf("got %s", got)
	}
}

// What a server wants on top is asked for with the next sign-in, beside what was
// allowed before, whichever program does that.
func TestMoreScopes(t *testing.T) {
	b := newBakery(t, mcptest.Rules{})
	a := b.program(nil)
	must(t, a.SignIn(t.Context(), []string{`Bearer scope="rolls"`}, opens))
	if got := WantsMore([]string{`Bearer error="insufficient_scope", scope="cakes ` + "\x01" + `"`}); len(got) != 1 || got[0] != "cakes" {
		t.Errorf("got %q", got)
	}
	a.wants([]string{"cakes"})
	b.running.Wait() // it is kept in the background
	must(t, b.program(nil).SignIn(t.Context(), nil, opens))
	if b.journal.Count("authorize bread rolls offline_access cakes") != 1 {
		t.Errorf("it was asked for %q", b.journal.Lines())
	}
}

// The user hears if the authorization server was not told, and is signed out.
func TestSignOutWithoutTheServer(t *testing.T) {
	b := newBakery(t, mcptest.Rules{})
	a := b.program(nil)
	must(t, a.SignIn(t.Context(), nil, opens))
	must(t, a.change(t.Context(), func(_ context.Context, now grant) (grant, bool, error) {
		now.RevokeURL = "http://127.0.0.1:1/revoke"
		return now, true, nil
	}))
	err := a.SignOut(t.Context())
	if err == nil || !strings.HasPrefix(err.Error(), "it is forgotten here, but 127.0.0.1:1 was not told") {
		t.Errorf("got %v", err)
	}
	b.clean(err.Error())
	if _, err := b.memory.Get(t.Context(), a.name); a.SignedIn() || !errors.Is(err, keys.ErrNotFound) {
		t.Errorf("it is still there: %v", err)
	}
}

// Without a key store it holds until the program ends, is renewed all the same,
// and nobody else looks for it.
func TestWithoutAKeyStore(t *testing.T) {
	b := newBakery(t, mcptest.Rules{})
	b.memory.Broken(t)
	a := b.program(nil)
	if err := a.SignIn(t.Context(), nil, opens); !errors.Is(err, keys.ErrNotKept) {
		t.Fatalf("got %v", err)
	}
	for range 2 {
		a.Load(t.Context())
		if got := b.says(a); got != "200" || !a.SignedIn() {
			t.Errorf("got %s", got)
		}
		b.gate.Expire(false)
	}
	if b.program(nil).SignedIn() {
		t.Error("another program is told that somebody is signed in")
	}
	if !strings.Contains(b.diary.String(), "only known until this program ends") {
		t.Errorf("the log says %q", b.diary)
	}
	if err := a.SignOut(t.Context()); a.SignedIn() || b.says(a) != "401" || err == nil {
		t.Errorf("after the sign-out: %v", err)
	}
}

// blocked keeps programs from marking who is signed in.
func (b *bakery) blocked() {
	b.t.Helper()
	marks := filepath.Join(b.folder, "signed-in")
	must(b.t, os.RemoveAll(marks))
	must(b.t, os.WriteFile(marks, nil, 0o600))
}

// Trouble with a file is no reason to throw away what a server gives only once.
func TestWithoutAMark(t *testing.T) {
	t.Run("a sign-in", func(t *testing.T) {
		b := newBakery(t, mcptest.Rules{})
		b.blocked()
		a := b.program(nil)
		if err := a.SignIn(t.Context(), nil, opens); !errors.Is(err, keys.ErrNotKept) {
			t.Errorf("got %v", err)
		}
		a.Load(t.Context())
		if got := b.says(a); got != "200" || !a.SignedIn() {
			t.Errorf("got %s", got)
		}
		must(t, a.SignOut(t.Context()))
		if _, err := b.memory.Get(t.Context(), a.name); a.SignedIn() || !errors.Is(err, keys.ErrNotFound) {
			t.Errorf("it is still there: %v", err)
		}
	})
	t.Run("a renewal", func(t *testing.T) {
		b := newBakery(t, mcptest.Rules{})
		a := b.program(nil)
		t.Run("without a store", func(t *testing.T) {
			b.memory.Broken(t)
			if err := a.SignIn(t.Context(), nil, opens); !errors.Is(err, keys.ErrNotKept) {
				t.Fatalf("got %v", err)
			}
		})
		b.blocked()
		for range 3 {
			b.gate.Expire(false)
			if got := b.says(a); got != "200" {
				t.Errorf("got %s", got)
			}
		}
	})
}

// Tokens that can't be read can't be taken back, so they are not thrown away
// either.
func TestSignOutOfALockedStore(t *testing.T) {
	b := newBakery(t, mcptest.Rules{})
	must(t, b.program(nil).SignIn(t.Context(), nil, opens))
	a := b.program(nil)
	t.Run("locked", func(t *testing.T) {
		b.memory.Locked(t)
		if err := a.SignOut(t.Context()); !errors.Is(err, keys.ErrLocked) || !a.SignedIn() {
			t.Errorf("got %v", err)
		}
	})
	must(t, a.SignOut(t.Context()))
	if n := b.journal.Count("revoke refresh_token"); n != 1 || a.SignedIn() {
		t.Errorf("it was asked %q", b.journal.Lines())
	}
	must(t, b.program(nil).SignIn(t.Context(), nil, opens))
	b.memory.Locked(t)
	must(t, a.Forget(t.Context())) // the server is gone from the file, so nobody would ask again
	if a.SignedIn() {
		t.Error("it is still there")
	}
}

// What a server says is shown in one line without anything that is secret.
func TestWords(t *testing.T) {
	a, err := newAgent(Server{URL: "https://bakery.example", Secrets: []string{"salt"}}, http.DefaultClient, func(s string) string { return s })
	must(t, err)
	if got := a.words("invalid_grant", "no salt\n\tno \x1b[2Jbread"); got != "invalid_grant: no *** no [2Jbread" {
		t.Errorf("got %q", got)
	}
	if got := a.words("", strings.Repeat("ä", 400)); len(got) > maxWords+3 || !strings.HasSuffix(got, "ä...") {
		t.Errorf("got %q", got)
	}
}

// No server gets a token that is for another, and none leads to this machine.
func TestAddresses(t *testing.T) {
	far, err := newAgent(Server{URL: "https://bakery.example/a/mcp?key=1"}, http.DefaultClient, nil)
	must(t, err)
	for resource, want := range map[string]bool{
		"https://bakery.example/a/mcp": true, "https://bakery.example/a/mcp/": true, "https://BAKERY.example:443/a": true, "https://bakery.example": true,
		"https://bakery.example/a/m": false, "https://bakery.example/b": false, "http://bakery.example/a/mcp": false, "https://bakery.example.org": false,
		"https://bakery.example:444/a/mcp": false, "https://bakery.example/a/mcp?key=1": false, "https://me@bakery.example/": false, "": false,
	} {
		if got := far.covers(resource); got != want {
			t.Errorf("%q: %v", resource, got)
		}
	}
	for address, want := range map[string]bool{
		"https://garden.example/x": true, "http://garden.example/x": false, "http://127.0.0.1:80/x": false, "https://localhost/x": false,
		"javascript:alert(1)": false, "file:///etc/passwd": false, "https://me:key@garden.example/": false, "-https://x": false, "": false,
	} {
		if got := far.safe(address) == nil; got != want {
			t.Errorf("%q: %v", address, got)
		}
	}
	a := NewAccount(Host{}, "x", Server{URL: "https://bakery.example/a/mcp"})
	for _, address := range []string{"http://bakery.example/a/mcp", "https://garden.example/a/mcp", "https://bakery.example:444/a/mcp"} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, address, http.NoBody)
		must(t, err)
		if a.goesTo(req.URL) {
			t.Errorf("a token goes to %s", address)
		}
	}
}
