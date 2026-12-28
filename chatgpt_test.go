package deshi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/chatgpt/chatgpttest"
	"github.com/afrase/deshi/internal/keys"
)

const plan = "plan"

// planned is a bakery that also has a connection with a ChatGPT plan, signed in.
func planned(t *testing.T, script ...fake.Step) (*bakery, *chatgpttest.OpenAI) {
	t.Helper()
	b, o := unplanned(t, &keys.Memory{}, script...)
	b.must(b.SignInChatGPT(t.Context(), plan, o.Browser))
	models, err := b.Refresh(t.Context(), plan)
	b.must(err)
	if got := fmt.Sprintf("%+v", models); len(models) != 2 || !strings.Contains(got, "ID:baker-1 Name:Baker Limits:{Window:200000 Output:0}") {
		t.Fatalf("got the models %s", got)
	}
	return b, o
}

func unplanned(t *testing.T, memory *keys.Memory, script ...fake.Step) (*bakery, *chatgpttest.OpenAI) {
	t.Helper()
	o := chatgpttest.New(t, script...)
	o.API.SetModels(fake.Model{ID: "baker-1", Efforts: []string{"low", "high"}})
	b := bakeryWithKeys(t, memory, func(c *Config) { c.HTTP = chatgpttest.Client(o.URL) })
	t.Cleanup(func() { b.noSecrets() })
	return b, o
}

// noSecrets checks that no token is in what was written to the disk or the log.
func (b *bakery) noSecrets() {
	b.t.Helper()
	if strings.Contains(b.diary.String(), chatgpttest.Crumb) {
		b.t.Errorf("a token is in the log: %s", b.diary)
	}
	b.must(filepath.WalkDir(b.config.Home, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path) //nolint:gosec // nobody else is in the test's folder
		if strings.Contains(string(data), chatgpttest.Crumb) {
			b.t.Errorf("a token is in %s", path)
		}
		return err
	}))
}

func (b *bakery) onPlan() *chat {
	b.t.Helper()
	s, err := b.Create(b.t.Context(), b.folder, Options{Connection: plan, Model: "baker-1", Effort: "high"})
	b.must(err)
	return b.watch(s)
}

// fails sends a message and gives the error that the turn ends with.
func (c *chat) fails(turn int) *Error {
	c.b.t.Helper()
	c.say("Bake")
	end := c.ends(turn)
	if end.Error == nil {
		c.b.t.Fatalf("the turn ended well: %+v", end)
	}
	if strings.Contains(end.Error.Error(), chatgpttest.Crumb) {
		c.b.t.Errorf("a token is in %v", end.Error)
	}
	return end.Error
}

func (b *bakery) status() ChatGPTStatus {
	b.t.Helper()
	s, err := b.ChatGPT(plan)
	b.must(err)
	return s
}

// again is another program with the same folder and key store.
func (b *bakery) again() *bakery {
	b.t.Helper()
	return b.another(b.config)
}

// another is a program with the same key store.
func (b *bakery) another(c Config) *bakery {
	b.t.Helper()
	h, err := newHarness(c, b.memory.Store())
	b.must(err)
	h.clock = b.time.clock()
	b.t.Cleanup(func() { b.must(h.Close(context.Background())) })
	other := *b
	other.Harness = h
	return &other
}

func TestChatOnAPlan(t *testing.T) {
	b, o := planned(
		t, fake.Reply{fake.Thinking("Look first."), fake.Command{Command: "echo rye"}}, fake.Reply{fake.Text("Rye.")}, fake.Reply{fake.Text("Oat.")},
	)
	c := b.onPlan()
	c.say("What is there?")
	if end := c.ends(1); end.Error != nil {
		t.Fatal(end.Error)
	}
	if changed := o.API.Changed(); changed != nil {
		t.Errorf("these requests did not go on from the one before: %v", changed)
	}
	c.closeAndCompare()

	next := b.again() // as after a restart
	if s := next.status(); !s.SignedIn || s.Email != "rye@bakery.example" {
		t.Errorf("after a restart: %+v", s)
	}
	d := next.onPlan()
	d.say("And now?")
	if end := d.ends(1); end.Error != nil {
		t.Error(end.Error)
	}
}

// A refresh token is good only once, so two programs with several chats each have to
// agree on who uses it.
func TestPlanIsRenewedOnce(t *testing.T) {
	const chats = 4
	b, o := planned(t)
	for range 4 * chats {
		o.API.Add(fake.Reply{fake.Text("Rye.")})
	}
	other := b.again()
	var all []*chat
	for range chats {
		all = append(all, b.onPlan(), other.onPlan())
	}
	for turn := 1; turn <= 2; turn++ {
		o.Expire(false)
		var wait sync.WaitGroup
		for _, c := range all {
			wait.Go(func() { c.say("Bake") })
		}
		wait.Wait()
		for _, c := range all {
			if end := c.ends(turn); end.Error != nil {
				t.Error(end.Error)
			}
		}
		if n := o.Count("renew"); n != turn {
			t.Errorf("after %d turns it was renewed %d times", turn, n)
		}
	}
}

func TestPlanErrors(t *testing.T) {
	coded := func(status int, code string) *chatgpttest.Refusal {
		return &chatgpttest.Refusal{Status: status, Body: `{"error":{"code":"` + code + `","message":"No, TOKEN."}}`}
	}
	for name, c := range map[string]struct {
		refusal *chatgpttest.Refusal
		kind    ErrorKind
		says    string
	}{
		"limit":        {coded(429, "subscription_sharing_usage_limit_exceeded"), KindNoMoney, ChatGPTUsage},
		"not eligible": {coded(403, "subscription_sharing_user_not_eligible"), KindNotAllowed, "this account"},
		"no scope":     {coded(403, "chatpass_v2_scope_not_authorized"), KindNotAllowed, "sign in again and allow it"},
		"unknown user": {coded(401, "subscription_sharing_invalid_user"), KindKeyRefused, "sign in again"},
		"busy":         {coded(503, "subscription_sharing_usage_unavailable"), KindOverloaded, "No, [key]."},
		"region":       {&chatgpttest.Refusal{Status: 403, Body: `{"detail":"not here"}`}, KindNotAllowed, "not here"},
		"early 401":    {&chatgpttest.Refusal{Status: 401, Body: `{"detail":"who?"}`}, KindKeyRefused, "doesn't take this ChatGPT sign-in: who?"},
	} {
		t.Run(name, func(t *testing.T) {
			b, o := planned(t)
			o.Do(func() { o.Refuse = c.refusal })
			err := b.onPlan().fails(1)
			if err.Kind != c.kind || !strings.Contains(err.Message, c.says) || err.Status != c.refusal.Status {
				t.Errorf("got %+v", err)
			}
			if !b.status().SignedIn {
				t.Error("that signed the user out")
			}
		})
	}
}

// The limit can come up while the model answers, and is no reason to ask again.
func TestPlanLimitInsideAReply(t *testing.T) {
	b, o := planned(t, fake.Reply{fake.Text("Ry"), fake.StreamError{Type: "subscription_sharing_usage_limit_exceeded", Message: "Used up."}})
	err := b.onPlan().fails(1)
	if err.Kind != KindNoMoney || err.Code != "subscription_sharing_usage_limit_exceeded" || !strings.Contains(err.Message, ChatGPTUsage) {
		t.Errorf("got %+v", err)
	}
	if n := len(o.API.Requests()); n != 1 {
		t.Errorf("it was asked %d times", n)
	}
}

func TestPlanIsTakenBack(t *testing.T) {
	b, o := planned(t, fake.Reply{fake.Text("Rye.")})
	c := b.onPlan()
	o.Expire(true)
	if err := c.fails(1); err.Kind != KindKeyRefused || !strings.Contains(err.Message, "sign in again") {
		t.Errorf("got %+v", err)
	}
	if s := b.status(); s.SignedIn {
		t.Errorf("got %+v", s)
	}
	if err := c.fails(2); err.Kind != KindNoKey {
		t.Errorf("got %+v", err)
	}
	b.must(b.SignInChatGPT(t.Context(), plan, o.Browser))
	c.say("And now?")
	if end := c.ends(3); end.Error != nil {
		t.Error(end.Error)
	}
	if n := o.Count("register"); n != 1 {
		t.Errorf("it was registered %d times", n)
	}
}

// Trouble that may pass must not cost the user the sign-in.
func TestPlanCanNotBeRenewedNow(t *testing.T) {
	b, o := planned(t, fake.Reply{fake.Text("Rye.")})
	c := b.onPlan()
	o.Expire(false)
	o.Do(func() {
		o.Renewals = &chatgpttest.Refusal{Status: http.StatusBadGateway, Body: "<title>Bad gateway</title>"}
	})
	if err := c.fails(1); err.Kind != KindOverloaded {
		t.Errorf("got %+v", err)
	}
	o.Do(func() { o.Renewals = nil })
	c.say("And now?")
	if end := c.ends(2); end.Error != nil {
		t.Error(end.Error)
	}
}

func TestSignInChatGPTFails(t *testing.T) {
	b, o := unplanned(t, &keys.Memory{})
	try := func(what string, want error, change func()) {
		t.Helper()
		o.Do(change)
		err := b.SignInChatGPT(t.Context(), plan, o.Browser)
		if err == nil || want != nil && !errors.Is(err, want) || strings.Contains(err.Error(), chatgpttest.Crumb) {
			t.Errorf("%s: got %v", what, err)
		}
		if b.status().SignedIn {
			t.Errorf("%s: signed in", what)
		}
		if all, _ := b.Connections(); len(all) != 1 {
			t.Errorf("%s: it left a connection", what)
		}
	}
	try("declined", ErrChatGPTDeclined, func() { o.Problem = "access_denied" })
	try("another error", nil, func() { o.Problem = "server_error" })
	try("not signed by OpenAI", nil, func() { o.Problem, o.BadIdentity = "", true })

	ctx, cancel := context.WithCancel(t.Context())
	if err := b.SignInChatGPT(ctx, plan, func(string) error { cancel(); return nil }); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	if err := b.SignInChatGPT(t.Context(), "work", o.Browser); err == nil {
		t.Error("it took the place of a key")
	}

	try("not only for us", nil, func() { o.BadIdentity, o.OddAudience = false, true })

	// Without the plan the connection stays, or nobody could make it forget the account.
	o.Do(func() { o.OddAudience, o.Withhold = false, "chatgpt.tokens.use.direct" })
	if err := b.SignInChatGPT(t.Context(), plan, o.Browser); !errors.Is(err, ErrChatGPTNoPlan) || !b.status().NoPlan {
		t.Errorf("without the plan: %v, %+v", err, b.status())
	}
	if all, _ := b.Connections(); len(all) != 2 {
		t.Errorf("without the plan there are %d connections", len(all))
	}

	o.Do(func() { o.Withhold = "" })
	b.must(b.SignInChatGPT(t.Context(), plan, o.Browser))
	o.Do(func() { o.Subject = "user-oat" })
	if err := b.SignInChatGPT(t.Context(), plan, o.Browser); err == nil || !strings.Contains(err.Error(), "another ChatGPT account") {
		t.Errorf("another account: %v", err)
	}
	if o.Count("register") != 1 || !b.status().SignedIn {
		t.Errorf("registered %d times, %+v", o.Count("register"), b.status())
	}
}

func TestSignOutChatGPT(t *testing.T) {
	b, o := planned(t, fake.Reply{fake.Text("Rye.")})
	c := b.again().onPlan() // another program that has the token, and isn't told
	c.say("Bake")
	if end := c.ends(1); end.Error != nil {
		t.Fatal(end.Error)
	}
	b.must(b.SignOutChatGPT(t.Context(), plan))
	b.must(b.SignOutChatGPT(t.Context(), plan))
	if err := c.fails(2); err.Kind != KindNoKey || !strings.Contains(err.Message, "nobody is signed in") {
		t.Errorf("got %+v", err)
	}
	if o.Count("revoke") != 1 || b.status().SignedIn {
		t.Errorf("revoked %d times, %+v", o.Count("revoke"), b.status())
	}
	b.must(b.SignInChatGPT(t.Context(), plan, o.Browser))
	o.Do(func() { o.NoRevoke = true })
	if err := b.SignOutChatGPT(t.Context(), plan); !errors.Is(err, ErrChatGPTNotRevoked) || b.status().SignedIn {
		t.Errorf("got %v, %+v", err, b.status())
	}
	b.must(b.DeleteConnection(plan))
	if s := b.status(); s != (ChatGPTStatus{}) {
		t.Errorf("after the connection was deleted: %+v", s)
	}
}

// Without a key store the user is signed in until the program ends, and nothing is
// written anywhere else.
func TestPlanWithoutAKeyStore(t *testing.T) {
	memory := &keys.Memory{}
	b, o := unplanned(t, memory, fake.Reply{fake.Text("Rye.")}, fake.Reply{fake.Text("Oat.")})
	memory.Broken(t)
	if err := b.SignInChatGPT(t.Context(), plan, o.Browser); !errors.Is(err, ErrNotKept) {
		t.Fatal(err)
	}
	c := b.onPlan()
	for turn := 1; turn <= 2; turn++ {
		c.say("Bake")
		if end := c.ends(turn); end.Error != nil {
			t.Error(end.Error)
		}
		o.Expire(false)
	}
	if !b.status().SignedIn || b.again().status().SignedIn {
		t.Errorf("here %+v, elsewhere %+v", b.status(), b.again().status())
	}
	_ = b.SignOutChatGPT(t.Context(), plan) // which says that the store may still have it
	if o.Count("revoke") != 1 || b.status().SignedIn {
		t.Errorf("revoked %d times, %+v", o.Count("revoke"), b.status())
	}
}

// What a plan is used for has no price, and the settings of a key have no place there.
func TestPlanIsNoKey(t *testing.T) {
	b, o := planned(t, fake.Reply{fake.Text("Rye.")})
	all, err := b.Connections()
	b.must(err)
	c := all[1]
	for what, change := range map[string]func(*Connection){
		"another address": func(c *Connection) { c.BaseURL = "https://garden.example" },
		"a key":           func(c *Connection) { c.KeyEnv = "OVEN_KEY" },
		"no account":      func(c *Connection) { c.Account = "" },
		"an unknown one":  func(c *Connection) { c.Account = "garden" },
		"another API":     func(c *Connection) { c.Models = map[string]Said{"baker-1": {API: APIMessages}} },
	} {
		changed := c
		change(&changed)
		if b.SaveConnection(changed) == nil {
			t.Errorf("%s was saved", what)
		}
	}
	if b.SetKey(plan, []byte("oven")) == nil {
		t.Error("it took a key")
	}
	c.Limits = map[string]Limits{"baker-1": {Window: 100_000, Output: 1000}} // which a plan takes no field for
	b.must(b.SaveConnection(c))
	d := b.onPlan()
	d.say("Bake")
	if end := d.ends(1); end.Error != nil {
		t.Error(end.Error)
	}
	if n := len(o.API.Requests()); n != 1 {
		t.Errorf("it took %d requests", n)
	}
}
