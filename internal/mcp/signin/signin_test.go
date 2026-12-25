package signin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/afrase/deshi/internal/keys"
	"github.com/afrase/deshi/internal/mcp"
	"github.com/afrase/deshi/internal/mcp/mcptest"
)

func TestMain(m *testing.M) {
	keys.InMemory()
	m.Run()
}

// bakery is a server that wants a sign-in, and a folder for what is kept.
type bakery struct {
	t       *testing.T
	gate    *mcptest.Gate
	journal *mcptest.Journal
	url     string // of the server
	folder  string
	diary   *bytes.Buffer
	running sync.WaitGroup // what the accounts do in the background
}

func newBakery(t *testing.T, rules mcptest.Rules) *bakery {
	t.Helper()
	b := &bakery{t: t, journal: mcptest.NewJournal(t), folder: t.TempDir(), diary: &bytes.Buffer{}}
	b.gate = mcptest.NewGate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(w, r.Body)
	}), b.journal, rules)
	web := httptest.NewServer(b.gate)
	t.Cleanup(web.Close)
	b.url = web.URL + "/mcp"
	t.Cleanup(func() {
		if n := b.journal.Count("a refresh token came twice"); n > 0 {
			t.Errorf("a refresh token was used twice: %q", b.journal.Lines())
		}
		b.clean(b.diary.String())
		must(t, filepath.WalkDir(b.folder, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			data, err := os.ReadFile(path) //nolint:gosec // nobody else is in the test's folder
			b.clean(path + string(data))
			return err
		}))
	})
	return b
}

// clean checks that a text has nothing in it that belongs to a token.
func (b *bakery) clean(text string) {
	b.t.Helper()
	if strings.Contains(text, mcptest.Crumb) {
		b.t.Errorf("a secret is in %q", text)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// program is the account as one more program has it. change may change what is
// said of the server.
func (b *bakery) program(change func(*Server)) *Account {
	b.t.Helper()
	s := Server{URL: b.url}
	if change != nil {
		change(&s)
	}
	b.t.Cleanup(b.running.Wait)
	transport := &http.Transport{}
	b.t.Cleanup(transport.CloseIdleConnections)
	return NewAccount(Host{
		Keys: keys.New(), Folder: b.folder, HTTP: &http.Client{Transport: transport},
		Log: slog.New(slog.NewTextHandler(b.diary, nil)),
		Run: func(f func()) bool { b.running.Go(f); return true },
	}, "mcp bakery "+b.t.Name()+b.folder, s)
}

// says calls the server with an account, and gives its status or the error.
func (b *bakery) says(a *Account) string {
	b.t.Helper()
	req, err := http.NewRequestWithContext(b.t.Context(), http.MethodPost, b.url, strings.NewReader("rye"))
	must(b.t, err)
	resp, err := a.Wrap(http.DefaultTransport).RoundTrip(req)
	if err != nil {
		b.clean(err.Error())
		if _, undone := errors.AsType[*mcp.UndoneError](err); !undone {
			b.t.Errorf("the error says nothing of the request: %v", err)
		}
		return err.Error()
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	must(b.t, err)
	b.clean(a.Clean(string(body)))
	if resp.StatusCode == http.StatusOK && string(body) != "rye" {
		b.t.Errorf("the server got %q", body)
	}
	return strconv.Itoa(resp.StatusCode)
}

// browser goes to an address as a user's would, and gives the page.
func browser(address string) (status int, page string, err error) {
	resp, err := http.Get(address) //nolint:gosec // the test's own server
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body), err
}

func opens(address string) error {
	_, _, err := browser(address)
	return err
}

func (b *bakery) fails(a *Account, open func(string) error, words string) {
	b.t.Helper()
	err := a.SignIn(b.t.Context(), nil, open)
	if err == nil || !strings.Contains(err.Error(), words) {
		b.t.Errorf("got %v, want %q", err, words)
		return
	}
	b.clean(err.Error())
}

func (b *bakery) wrote(want ...string) {
	b.t.Helper()
	if got := b.journal.Lines(); !slices.Equal(got, want) {
		b.t.Errorf("it was asked for\n%q\nand not for\n%q", got, want)
	}
}

func TestTheWholeWay(t *testing.T) {
	b := newBakery(t, mcptest.Rules{})
	ours, theirs := b.program(nil), b.program(nil)
	if got := b.says(ours); got != "401" || ours.SignedIn() {
		t.Errorf("before it: %s", got)
	}
	page := make(chan string, 1)
	must(t, ours.SignIn(t.Context(), nil, func(address string) error {
		u, err := url.Parse(address)
		must(t, err)
		q := u.Query()
		if back, err := url.Parse(q.Get("redirect_uri")); err != nil || back.Hostname() != "localhost" || back.Path != "/callback" {
			t.Errorf("it comes back to %q", q.Get("redirect_uri"))
		}
		if len(q.Get("state")) < 20 || q.Get("prompt") != "consent" {
			t.Errorf("the address is %s", address)
		}
		_, text, err := browser(address)
		page <- text
		return err
	}))
	if text := <-page; !strings.Contains(text, pageDone) {
		t.Errorf("the page says %q", text)
	}
	if got := b.says(ours); got != "200" || !ours.SignedIn() {
		t.Errorf("after it: %s", got)
	}
	theirs.Load(t.Context())
	if got := b.says(theirs); got != "200" {
		t.Errorf("another program: %s", got)
	}

	// Again, and the same client is used.
	must(t, theirs.SignIn(t.Context(), nil, opens))
	b.gate.Expire(false)
	if got := b.says(ours); got != "200" { // with what the other has got
		t.Errorf("after it was refused: %s", got)
	}
	must(t, theirs.SignOut(t.Context()))
	if ours.SignedIn() || b.says(ours) != "401" || b.says(theirs) != "401" {
		t.Error("it still holds")
	}
	must(t, theirs.SignOut(t.Context()))
	b.wrote("register client-1", "authorize bread offline_access", "code", "authorize bread offline_access", "code", "refresh", "revoke refresh_token", "revoke access_token")
}

// Each kind of server that a sign-in works with, and what is asked for there.
func TestKindsOfServers(t *testing.T) {
	for name, c := range map[string]struct {
		rules     mcptest.Rules
		server    func(*Server)
		challenge string
		want      string // the scopes
	}{
		"an old one that is its own":       {rules: mcptest.Rules{Silent: true}, want: "offline_access"},
		"the challenge names the scopes":   {challenge: `Bearer scope="rolls buns"`, want: "rolls buns offline_access"},
		"the user names the scopes":        {server: func(s *Server) { s.Scopes = []string{"rolls"} }, challenge: `Bearer scope="buns"`, want: "rolls offline_access"},
		"a client with a secret":           {rules: mcptest.Rules{Method: "client_secret_basic"}, want: "bread offline_access"},
		"with the secret in the body":      {rules: mcptest.Rules{Method: "client_secret_post"}, want: "bread offline_access"},
		"a client by hand":                 {rules: mcptest.Rules{Client: "baker", NoRegistration: true}, server: func(s *Server) { s.ClientID = "baker" }, want: "bread offline_access"},
		"a client by hand with its secret": {rules: mcptest.Rules{Client: "baker", Secret: "salt & rye", Method: "client_secret_basic"}, server: func(s *Server) { s.ClientID, s.ClientSecret = "baker", "salt & rye" }, want: "bread offline_access"},
		"the user names the metadata": {
			rules: mcptest.Rules{Silent: true},
			server: func(s *Server) {
				s.MetadataURL = strings.TrimSuffix(s.URL, "/mcp") + "/.well-known/oauth-authorization-server"
			},
			want: "bread offline_access",
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, c.rules)
			a := b.program(c.server)
			var challenge []string
			if c.challenge != "" {
				challenge = []string{c.challenge}
			}
			must(t, a.SignIn(t.Context(), challenge, opens))
			b.gate.Expire(false)
			if got := b.says(a); got != "200" {
				t.Errorf("got %s", got)
			}
			if b.journal.Count("authorize "+c.want) != 1 || b.journal.Count("refresh") != 1 {
				t.Errorf("it was asked for %q", b.journal.Lines())
			}
		})
	}
	t.Run("only its host is named", func(t *testing.T) {
		b := newBakery(t, mcptest.Rules{})
		b.gate.Change(func(r *mcptest.Rules) { r.Resource = strings.TrimSuffix(b.url, "/mcp") })
		a := b.program(nil)
		must(t, a.SignIn(t.Context(), nil, opens))
		if got := b.says(a); got != "200" {
			t.Errorf("got %s", got)
		}
	})
}

func TestSignInsThatFail(t *testing.T) {
	for name, c := range map[string]struct {
		rules  mcptest.Rules
		server func(*Server)
		words  string
	}{
		"nobody registers":     {rules: mcptest.Rules{NoRegistration: true}, words: `registers no programs by itself. Register one there, with http://localhost:PORT/callback`},
		"no PKCE":              {rules: mcptest.Rules{NoPKCE: true}, words: "doesn't say that it knows PKCE"},
		"no sign-in":           {rules: mcptest.Rules{Silent: true, NoSignIn: true}, words: "it offers no sign-in"},
		"no metadata":          {rules: mcptest.Rules{NoSignIn: true}, words: "it has no metadata"},
		"for another server":   {rules: mcptest.Rules{Resource: "https://garden.example/mcp"}, words: "meant for another address"},
		"the user says no":     {rules: mcptest.Rules{Deny: "access_denied"}, words: "refused it: access_denied: the baker said no"},
		"from somebody else":   {rules: mcptest.Rules{Issuer: "https://garden.example", Deny: "access_denied"}, words: "is not from the server that was asked"},
		"an unknown client":    {rules: mcptest.Rules{Client: "baker", Secret: "salt", Method: "client_secret_post"}, server: func(s *Server) { s.ClientID, s.ClientSecret = "baker", "pepper" }, words: "gave no token: it answered with HTTP 401: invalid_client: not with ***"},
		"metadata without TLS": {server: func(s *Server) { s.MetadataURL = "http://garden.example/" }, words: "it has to begin with https://"},
		"a server without TLS": {server: func(s *Server) { s.URL = "http://garden.example/mcp" }, words: "it has to begin with https://"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, c.rules)
			a := b.program(c.server)
			b.fails(a, opens, c.words)
			if a.SignedIn() {
				t.Error("somebody is signed in")
			}
		})
	}
	t.Run("the browser isn't there", func(t *testing.T) {
		b := newBakery(t, mcptest.Rules{})
		b.fails(b.program(nil), func(string) error { return errors.New("no screen") }, "the browser was not opened: no screen")
		b.fails(b.program(nil), func(string) error { panic("no screen") }, "a fault in the program")
	})
	t.Run("the port is taken", func(t *testing.T) {
		b := newBakery(t, mcptest.Rules{})
		d, err := newDoor(t.Context(), 0)
		must(t, err)
		defer d.close()
		b.fails(b.program(func(s *Server) { s.Port = d.port }), opens, fmt.Sprintf("can't come back to the port %d", d.port))
	})
	t.Run("nobody comes", func(t *testing.T) {
		defer func(old time.Duration) { limit = old }(limit)
		limit = time.Millisecond
		b := newBakery(t, mcptest.Rules{})
		b.fails(b.program(nil), func(string) error { return nil }, "nobody signed in within")
	})
}

// Others may come to the door too. They change nothing, and once somebody was let
// in or the sign-in was called off nobody is there.
func TestTheDoor(t *testing.T) {
	b := newBakery(t, mcptest.Rules{})
	a := b.program(nil)
	var back string
	must(t, a.SignIn(t.Context(), nil, func(address string) error {
		u, err := url.Parse(address)
		must(t, err)
		back = u.Query().Get("redirect_uri")
		for _, query := range []string{"", "?state=wrong&code=1", "?state=&error=access_denied"} {
			if status, page, err := browser(back + query); err != nil || status != http.StatusBadRequest || !strings.Contains(page, pageWrong) {
				t.Errorf("%q got %d, %q, %v", query, status, page, err)
			}
		}
		if status, _, err := browser(strings.TrimSuffix(back, "callback")); err != nil || status != http.StatusNotFound {
			t.Errorf("another path got %d, %v", status, err)
		}
		return opens(address)
	}))
	if _, _, err := browser(back); err == nil {
		t.Error("the door is still open")
	}

	ctx, cancel := context.WithCancelCause(t.Context())
	enough := errors.New("enough")
	err := a.SignIn(ctx, nil, func(address string) error {
		u, err := url.Parse(address)
		must(t, err)
		back = u.Query().Get("redirect_uri")
		cancel(enough)
		return nil
	})
	if !errors.Is(err, enough) {
		t.Errorf("got %v", err)
	}
	if _, _, err := browser(back); err == nil {
		t.Error("the door is still open after it was called off")
	}
	if got := b.says(a); got != "200" { // what was there before still holds
		t.Errorf("then it says %s", got)
	}
	// The client may have been the reason, so the next one is new.
	must(t, a.SignIn(t.Context(), nil, opens))
	if b.journal.Count("register client-1") != 1 || !slices.ContainsFunc(b.journal.Lines()[1:], func(s string) bool { return strings.HasPrefix(s, "register") }) {
		t.Errorf("it was asked for %q", b.journal.Lines())
	}
}

// A host that sends a request for metadata elsewhere doesn't take along where it
// came from: there may be a key in the server's address.
func TestARedirectTellsNoAddress(t *testing.T) {
	came := make(chan http.Header, 10)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		came <- r.Header.Clone()
		http.NotFound(w, r)
	}))
	defer other.Close()
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/login", http.StatusFound)
	}))
	defer host.Close()
	b := newBakery(t, mcptest.Rules{})
	b.url = host.URL + "/mcp?key=" + mcptest.Crumb
	b.fails(b.program(nil), opens, "it offers no sign-in")
	if len(came) == 0 {
		t.Error("nobody was sent on")
	}
	for range len(came) {
		if h := <-came; strings.Contains(fmt.Sprint(h), mcptest.Crumb) || h.Get("Referer") != "" {
			t.Errorf("the other one got %v", h)
		}
	}
}
