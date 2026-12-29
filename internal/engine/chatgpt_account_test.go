package engine

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/chatgpt/chatgpttest"
	"github.com/afrase/deshi/internal/keys"
)

// between sees each request first, and answers those itself that it takes.
type between struct {
	next http.RoundTripper
	do   func(*http.Request) (resp *http.Response, taken bool, err error)
}

func (b between) RoundTrip(req *http.Request) (*http.Response, error) {
	if resp, taken, err := b.do(req); taken {
		return resp, err
	}
	return b.next.RoundTrip(req)
}

// with is another program, whose requests go through do.
func (b *bakery) with(do func(*http.Request) (*http.Response, bool, error)) *bakery {
	b.t.Helper()
	c := b.config
	c.HTTP = &http.Client{Transport: between{c.HTTP.Transport, do}}
	return b.another(c)
}

// undone runs what a helper leaves for the end of a test sooner.
type undone []func()

func (u *undone) Cleanup(f func()) { *u = append(*u, f) }

func (u *undone) now() {
	for _, f := range *u {
		f()
	}
}

// Whatever a server or the way there says, a token of it is in no event and no file.
func TestPlanTokenIsInNoError(t *testing.T) {
	for name, says := range map[string]struct {
		status int // 0: there is no answer
		body   string
	}{
		"in a reply":       {200, `data: {"type":"error","error":{"type":"invalid_request_error","message":"not TOKEN"}}` + "\n\n"},
		"as the reply":     {200, `{"error":{"message":"not TOKEN"}}`},
		"a refusal":        {400, `{"error":{"message":"not TOKEN"}}`},
		"with an escape":   {400, `{"error":{"message":"not HIDDEN"}}`},
		"a form, hidden":   {403, `{"detail":[{"msg":"not HIDDEN"}]}`},
		"a plan's":         {503, `{"error":{"code":"subscription_sharing_usage_unavailable","message":"not TOKEN","param":"TOKEN"}}`},
		"a plan's, hidden": {503, `{"error":{"code":"subscription_sharing_usage_unavailable","message":"not HIDDEN"}}`},
		"on the way":       {0, "can't send TOKEN"},
	} {
		t.Run(name, func(t *testing.T) {
			b, _ := planned(t)
			asked := 0
			c := b.with(func(req *http.Request) (*http.Response, bool, error) {
				if !strings.HasSuffix(req.URL.Path, "/responses") {
					return nil, false, nil
				}
				asked++
				token := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
				body := strings.NewReplacer("TOKEN", token, "HIDDEN", strings.ReplaceAll(token, "-", `\u002d`)).Replace(says.body)
				if says.status == 0 {
					return nil, true, errors.New(body)
				}
				header := http.Header{"X-Request-Id": {"req " + token}, "X-Should-Retry": {"false"}}
				return &http.Response{StatusCode: says.status, Header: header, Body: io.NopCloser(strings.NewReader(body))}, true, nil
			}).onPlan()
			err := c.fails(1)
			all := strings.ReplaceAll(err.RequestID+err.Param+err.Message, `\u002d`, "-") // as whoever reads it would
			if strings.Contains(all, chatgpttest.Crumb) {
				t.Errorf("a token is in %+v", err)
			}
			if says.status == 503 && asked != 1 {
				t.Errorf("it was asked %d times, and had said that this is no use", asked)
			}
		})
	}
}

func TestPlanSecretsOfTheSignIn(t *testing.T) {
	b, o := planned(t)
	o.Expire(false)
	other := b.with(func(req *http.Request) (*http.Response, bool, error) {
		if !strings.HasSuffix(req.URL.Path, "/oauth/token") {
			return nil, false, nil
		}
		form, err := io.ReadAll(req.Body)
		return nil, true, errors.Join(errors.New("can't send "+string(form)), err)
	})
	if _, err := other.Refresh(t.Context(), plan); err == nil || strings.Contains(err.Error(), chatgpttest.Crumb) {
		t.Errorf("got %v", err)
	}
}

// The key store is one for all homes of a user.
func TestPlansOfTwoHomes(t *testing.T) {
	b, o := planned(t, fake.Reply{fake.Text("Rye.")})
	elsewhere := b.config
	elsewhere.Home = t.TempDir()
	second := b.another(elsewhere)
	o.Do(func() { o.Subject, o.Email = "user-oat", "oat@bakery.example" })
	b.must(second.SignInChatGPT(t.Context(), plan, o.Browser))
	b.must(second.SignOutChatGPT(t.Context(), plan))

	o.Expire(false) // so that it needs the refresh token, which has to be its own
	c := b.again().onPlan()
	c.say("Bake")
	if end := c.ends(1); end.Error != nil {
		t.Error(end.Error)
	}
}

// Tokens that the key store can't take are this program's only. Others must not use up
// the ones before again, and have them back once the store works.
func TestPlanRenewedWhileTheKeysAreLocked(t *testing.T) {
	b, o := planned(t)
	for range 4 {
		o.API.Add(fake.Reply{fake.Text("Rye.")})
	}
	well := func(c *chat, turn int) {
		t.Helper()
		c.say("Bake")
		if end := c.ends(turn); end.Error != nil {
			t.Error(end.Error)
		}
	}
	var locked undone
	lock := true
	first := b.with(func(req *http.Request) (*http.Response, bool, error) {
		if lock && strings.HasSuffix(req.URL.Path, "/oauth/token") {
			b.memory.Locked(&locked) // just as OpenAI gives the next ones
		}
		return nil, false, nil
	})
	c, d := first.onPlan(), b.again().onPlan()
	o.Expire(false)
	well(c, 1)
	locked.now()
	if err := d.fails(1); err.Kind != KindNoKey {
		t.Errorf("another program: %+v", err)
	}
	if n := o.Count("renew"); n != 1 || !first.status().SignedIn {
		t.Errorf("renewed %d times, %+v", n, first.status())
	}

	lock = false
	o.Expire(false)
	well(c, 2)
	well(c, 3)
	well(d, 2)
}

func TestSignInChatGPTTwice(t *testing.T) {
	b, o := unplanned(t, &keys.Memory{})
	other := b.again()
	ctx, cancel := context.WithCancel(t.Context())
	err := b.SignInChatGPT(ctx, plan, func(string) error {
		if err := b.SignInChatGPT(t.Context(), plan, o.Browser); err == nil || !strings.Contains(err.Error(), "waiting in the browser") {
			t.Errorf("a second one here: %v", err)
		}
		b.must(other.SignInChatGPT(t.Context(), plan, o.Browser))
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) || !b.status().SignedIn {
		t.Errorf("got %v, %+v", err, b.status())
	}
	if all, _ := b.Connections(); len(all) != 2 {
		t.Error("the one that was given up took the connection of the other with it")
	}

	b.must(b.DeleteConnection(plan))
	err = b.SignInChatGPT(t.Context(), plan, func(address string) error {
		b.must(other.SignInChatGPT(t.Context(), plan, o.Browser))
		o.Do(func() { o.Subject = "user-oat" })
		return o.Browser(address)
	})
	if err == nil || !strings.Contains(err.Error(), "another ChatGPT account") || b.status().Email != "rye@bakery.example" {
		t.Errorf("another user meanwhile: %v, %+v", err, b.status())
	}
}

func TestSignInChatGPTGivenUpLate(t *testing.T) {
	b, o := unplanned(t, &keys.Memory{})
	ctx, cancel := context.WithCancel(t.Context())
	other := b.with(func(req *http.Request) (*http.Response, bool, error) {
		if strings.HasSuffix(req.URL.Path, "/oauth/token") {
			cancel()
		}
		return nil, false, nil
	})
	if err := other.SignInChatGPT(ctx, plan, o.Browser); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	if o.Count("revoke") != 1 || b.status().SignedIn {
		t.Errorf("revoked %d times, %+v", o.Count("revoke"), b.status())
	}
}

// A connection that somebody broke by hand may be one with a key.
func TestSignInChatGPTKeepsABrokenConnection(t *testing.T) {
	b, o := unplanned(t, &keys.Memory{})
	path := filepath.Join(b.config.Home, "connections.json")
	before, err := os.ReadFile(path)
	b.must(err)
	broken := strings.Replace(string(before), `"name"`, `"silence":"long","name"`, 1)
	b.must(os.WriteFile(path, []byte(broken), 0o600))
	if err := b.SignInChatGPT(t.Context(), "work", o.Browser); err == nil || !strings.Contains(err.Error(), "can't be used") {
		t.Errorf("got %v", err)
	}
	after, err := os.ReadFile(path)
	if b.must(err); string(after) != broken {
		t.Errorf("the file was changed to %s", after)
	}
}

// Nobody's connection is made or deleted before a sign-in has worked: another program
// may use the name meanwhile.
func TestSignInChatGPTLeavesTheNameToOthers(t *testing.T) {
	b, o := unplanned(t, &keys.Memory{})
	other := b.again()
	give := func(up func()) error {
		ctx, cancel := context.WithCancel(t.Context())
		return b.SignInChatGPT(ctx, plan, func(string) error { up(); cancel(); return nil })
	}
	err := other.SignInChatGPT(t.Context(), plan, func(address string) error {
		if err := give(func() {}); !errors.Is(err, context.Canceled) {
			t.Errorf("got %v", err)
		}
		return o.Browser(address)
	})
	b.must(err)
	if all, _ := b.Connections(); len(all) != 2 {
		t.Errorf("signed in, with %d connections", len(all))
	}

	b.must(b.DeleteConnection(plan))
	keyed := Connection{Name: plan, API: APIMessages, BaseURL: "https://garden.example"}
	if err := give(func() { b.must(other.SaveConnection(keyed)) }); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	if all, _ := b.Connections(); len(all) != 2 || all[1].Account != "" {
		t.Errorf("the one with a key is gone: %+v", all)
	}

	b.must(b.DeleteConnection(plan))
	revoked := o.Count("revoke")
	err = b.SignInChatGPT(t.Context(), plan, func(address string) error {
		b.must(other.SaveConnection(keyed))
		return o.Browser(address)
	})
	if err == nil || b.status() != (ChatGPTStatus{}) || o.Count("revoke") != revoked+1 {
		t.Errorf("the name was taken meanwhile: %v, %+v", err, b.status())
	}
}

// The user may edit the file, and still has to get rid of the sign-in.
func TestSignInOutlivesItsConnection(t *testing.T) {
	for _, name := range []string{"broken", "gone"} {
		for way, end := range map[string]func(*bakery) error{
			"deleted":    func(b *bakery) error { return b.DeleteConnection(plan) },
			"signed out": func(b *bakery) error { return b.SignOutChatGPT(b.t.Context(), plan) },
		} {
			t.Run(name+" and "+way, func(t *testing.T) {
				b, o := planned(t)
				path := filepath.Join(b.config.Home, "connections.json")
				data, err := os.ReadFile(path)
				b.must(err)
				text := strings.Replace(string(data), `"account"`, `"silence":"long","account"`, 1)
				if name == "gone" { // it is the last one
					text = strings.TrimRight(text[:strings.LastIndex(text, "{")], " \n,") + "]}"
				}
				b.must(os.WriteFile(path, []byte(text), 0o600))
				all, _ := b.Connections()
				if len(all) != 1 {
					t.Fatalf("the edit did not work: %s", text)
				}
				if name == "broken" && b.SaveConnection(Connection{Name: plan, API: APIMessages, BaseURL: "https://garden.example"}) == nil {
					t.Error("one with a key took its place")
				}
				if err := end(b); err != nil && (name != "gone" || way != "deleted") {
					t.Error(err)
				}
				if o.Count("revoke") != 1 || b.status() != (ChatGPTStatus{}) {
					t.Errorf("revoked %d times, %+v", o.Count("revoke"), b.status())
				}
			})
		}
	}
}
