package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/keys"
)

// A gateway that lists models by their names alone has their sizes at another
// address. Then a chat is made shorter before the server refuses it.
func TestAGatewayHasTheLimitsElsewhere(t *testing.T) {
	for _, form := range []fake.Info{fake.InfoGroups, fake.InfoDeployments} {
		t.Run(string(form), func(t *testing.T) {
			b := newBakery(t, nil, fake.Reply{fake.Text("The user bakes.")}, fake.Reply{fake.Text("Baked.")})
			b.server.SetModels(
				fake.Model{ID: "loaf", Window: 10_000, Output: 4000, Silent: true, Refuses: fake.HTTPError{Status: 500}},
				fake.Model{ID: "bun", Window: 200_000, Output: 9000, Adaptive: true, Silent: true},
			)
			b.server.SetInfo(form)
			conn, err := b.connections.Get("work")
			b.must(err)
			conn.Limits = map[string]Limits{"bun": {Window: 50_000}}
			b.must(b.SaveConnection(conn))
			models, err := b.Refresh(t.Context(), "work")
			b.must(err)
			want := []Model{
				{ID: "loaf", Name: "loaf", Limits: Limits{Window: 10_000, Output: 2500}, LimitsFrom: FromServer, Adaptive: new(false), Efforts: []string{}, EffortsFrom: FromServer, API: APIMessages, APIFrom: FromUser},
				{ID: "bun", Name: "bun", Limits: Limits{Window: 50_000, Output: 9000}, LimitsFrom: FromUser, API: APIMessages, APIFrom: FromUser},
			}
			if !reflect.DeepEqual(models, want) {
				t.Errorf("got  %+v\nwant %+v", models, want)
			}
			s, err := b.Create(t.Context(), b.folder, Options{Connection: "work", Model: "loaf"})
			b.must(err)
			c := b.watch(s)
			c.say(strings.Repeat("Bake rye. ", 2500))
			c.ends(1)
			if n := len(compactions(c.events())); n != 1 || strings.Contains(string(b.last().Body), `"thinking"`) || !strings.Contains(string(b.last().Body), `"max_tokens":2500,`) {
				t.Errorf("it was made shorter %d times, and %.200s was sent", n, b.last().Body)
			}
		})
	}
}

// Some servers refuse a request if the chat and the longest reply don't fit
// together. What a gateway says of the limits must not make a short chat fail
// there, also if its window is wrong and the user typed the right one.
func TestTheLongestReplyLeavesRoomForTheChat(t *testing.T) {
	for name, c := range map[string]struct {
		window, typed int
		told          fake.Model
	}{
		"most of the window": {65_536, 0, fake.Model{Window: 65_536, Output: 60_000}},
		"a typed window":     {60_000, 60_000, fake.Model{Window: 200_000, Output: 64_000}},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, func(config *Config) {
				config.HTTP = &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
					if r.Method != http.MethodPost {
						return http.DefaultTransport.RoundTrip(r)
					}
					body, err := io.ReadAll(r.Body)
					if err != nil {
						return nil, err
					}
					var sent struct {
						Longest int `json:"max_tokens"`
					}
					if err := json.Unmarshal(body, &sent); err != nil {
						return nil, err
					}
					if len(body)/4+sent.Longest > c.window {
						refusal := `{"error":{"code":"context_length_exceeded","message":"too long"}}`
						return &http.Response{StatusCode: http.StatusBadRequest, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(refusal))}, nil
					}
					r = r.Clone(r.Context())
					r.Body = io.NopCloser(bytes.NewReader(body))
					return http.DefaultTransport.RoundTrip(r)
				})}
			})
			c.told.ID, c.told.Silent = "loaf", true
			b.server.SetModels(c.told)
			b.server.SetInfo(fake.InfoDeployments)
			b.typeSize(int64(c.typed))
			if _, err := b.Refresh(t.Context(), "work"); err != nil {
				t.Fatal(err)
			}
			s, err := b.Create(t.Context(), b.folder, Options{Connection: "work", Model: "loaf"})
			b.must(err)
			chat := b.watch(s)
			for i := range 6 {
				b.server.Add(fake.Reply{fake.Text("Baked.")})
				chat.say(strings.Repeat("Bake rye. ", 1000))
				if end := chat.ends(i + 1); end.How != "done" {
					t.Fatalf("turn %d ended as %+v, %v", i+1, end, end.Error)
				}
			}
			if n := len(compactions(chat.events())); n != 0 {
				t.Errorf("it was made shorter %d times", n)
			}
		})
	}
}

// A Refresh that is called off while the gateway is asked for the limits changes
// nothing. If its time is up then, the list that was there in time is kept, unless
// limits that were known would be lost.
func TestARefreshThatEndsEarly(t *testing.T) {
	var hangs func() // called when the gateway is asked for the limits
	b := newBakery(t, func(c *Config) {
		c.HTTP = &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
			if hangs != nil && strings.HasSuffix(r.URL.Path, "/info") {
				hangs()
				<-r.Context().Done()
				return nil, r.Context().Err()
			}
			return http.DefaultTransport.RoundTrip(r)
		})}
	})
	loaf := fake.Model{ID: "loaf", Window: 100_000, Silent: true}
	b.server.SetModels(loaf)
	b.server.SetInfo(fake.InfoDeployments)
	if _, err := b.Refresh(t.Context(), "work"); err != nil {
		t.Fatal(err)
	}
	b.server.SetModels(loaf, fake.Model{ID: "bun", Silent: true})

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	hangs = cancel
	if models, err := b.Refresh(ctx, "work"); !errors.Is(err, context.Canceled) {
		t.Errorf("called off, it gave %+v, %v", models, err)
	}
	if models, err := b.Models("work"); err != nil || len(models) != 1 || models[0].Limits.Window != 100_000 {
		t.Errorf("then there is %+v, %v", models, err)
	}

	hangs = func() {}
	ctx, cancel = context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if models, err := b.Refresh(ctx, "work"); !keptTheList(err) {
		t.Errorf("out of time, it gave %+v, %v", models, err)
	}
	if models, err := b.Models("work"); err != nil || len(models) != 1 || models[0].Limits.Window != 100_000 {
		t.Errorf("then there is %+v, %v", models, err)
	}
	b.server.SetModels(fake.Model{ID: "bun", Silent: true}, fake.Model{ID: "rye", Silent: true})
	ctx, cancel = context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if models, err := b.Refresh(ctx, "work"); err != nil || len(models) != 2 {
		t.Errorf("out of time with nothing to lose, it gave %+v, %v", models, err)
	}
}

// Even the same account in the same folder may have independent key stores.
func TestIndependentKeyStores(t *testing.T) {
	b := newBakery(t, nil)
	memory := new(keys.Memory)
	other, err := newHarness(b.config, memory.Store())
	b.must(err)
	defer func() { b.must(other.Close(t.Context())) }()
	b.must(other.SetKey("work", []byte("oat")))
	all, err := b.Connections()
	b.must(err)

	// Both read through cold caches so a cached key cannot hide a broken store.
	read := func(m *keys.Memory) *Harness {
		t.Helper()
		h, err := newHarness(b.config, m.Store())
		b.must(err)
		return h
	}
	available := read(memory)
	defer func() { b.must(available.Close(t.Context())) }()
	unavailable := read(b.memory)
	defer func() { b.must(unavailable.Close(t.Context())) }()
	b.memory.Locked(t)
	blocked := make(chan error, 1)
	go func() {
		_, err := unavailable.connections.Key(t.Context(), all[0])
		blocked <- err
	}()
	key, err := available.connections.Key(t.Context(), all[0])
	if err != nil || string(key) != "oat" {
		t.Errorf("the independent store could not supply its key: %v", err)
	}
	if err := <-blocked; !errors.Is(err, keys.ErrLocked) {
		t.Errorf("reading the locked store gave %v", err)
	}
}

func TestSharedKeyStore(t *testing.T) {
	b := newBakery(t, nil)
	other, err := newHarness(b.config, b.memory.Store())
	b.must(err)
	defer func() { b.must(other.Close(t.Context())) }()
	all, err := other.Connections()
	b.must(err)
	key, err := other.connections.Key(t.Context(), all[0])
	if err != nil || string(key) != secret {
		t.Errorf("a fresh harness could not read the shared key: %v", err)
	}
}

// senders gives a header of all requests for a reply so far.
func (b *bakery) senders(header string) []string {
	var all []string
	for _, r := range b.posts() {
		all = append(all, r.Header.Get(header))
	}
	return all
}

// Every request for a chat says which one it is: a try and the next, the
// request for a summary and a question. A fork is another chat, and a chat that
// was rewound is the same one.
func TestRequestsSayWhichChatTheyAreOf(t *testing.T) {
	said := func(text string) fake.Step { return fake.Reply{fake.Text(text)} }
	b := newBakery(t, nil, overloaded, said("Rye."), said("The user bakes."), said("Bake rye"), said("Oat."), said("Spelt."))
	b.server.SetSessionHeader("X-Session-Id")
	if _, err := b.Refresh(t.Context(), "work"); err != nil {
		t.Error(err)
	}
	c := b.create()
	c.say("Which flour?")
	c.ends(1)
	c.compact("", false)
	c.ends(2)
	if _, err := c.Ask(t.Context(), question); err != nil {
		t.Error(err)
	}
	fork := c.fork(0, "")
	fork.say("And now?")
	fork.ends(3)
	first := slices.IndexFunc(c.events(), func(e Event) bool { _, ok := e.Body.(Input); return ok })
	if _, err := c.Rewind(t.Context(), c.events()[first].N); err != nil {
		t.Fatal(err)
	}
	c.say("Another?")
	c.ends(3)
	id, other := c.Info().ID, fork.Info().ID
	if got, want := b.senders("X-Session-Id"), []string{id, id, id, id, other, id}; id == other || !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// A gateway may use the app title from the last request in the chat.
func TestChatTitleHeader(t *testing.T) {
	both(t, func(t *testing.T, over API) {
		t.Helper()
		b := newBakery(t, nil, yes, yes, yes, yes)
		b.over(over)
		chat := b.create()
		chat.asks("Bake")
		chat.asks("Slice")
		b.edit(func(c *Connection) { c.Headers = map[string]string{"x-title": "Bakery"} })
		chat.asks("Wrap")
		b.edit(func(c *Connection) { c.Headers = map[string]string{"X-Title": ""} })
		chat.asks("Pack")
		if got := b.senders("X-Title"); !slices.Equal(got, []string{"Deshi", "Deshi", "Bakery", ""}) {
			t.Errorf("app titles: %q", got)
		}
	})
}

// The connection's own headers win, and what they call a variable is none for a
// command.
func TestTheConnectionNamesTheSessionHeader(t *testing.T) {
	b := newBakery(
		t, func(c *Config) { c.Env = func(string) []string { return []string{"PATH=/usr/bin:/bin", "TEAM=rye"} } },
		fake.Reply{fake.Command{Command: `echo "[$DESHI_SESSION]"`}}, fake.Reply{fake.Text("None.")}, fake.Reply{fake.Text("Yes.")},
	)
	b.server.SetSessionHeader("X-Loaf")
	conn, err := b.connections.Get("work")
	b.must(err)
	conn.Headers = map[string]string{"x-session-id": "", "X-Loaf": "${TEAM}-${DESHI_SESSION}"}
	b.must(b.SaveConnection(conn))
	if _, err := b.Refresh(t.Context(), "work"); err != nil {
		t.Error(err)
	}
	c := b.create()
	c.say("Which chat?")
	c.ends(1)
	conn.Headers = map[string]string{"X-Session-Id": "garden", "X-Loaf": "l1"}
	b.must(b.SaveConnection(conn))
	c.say("Which one now?")
	c.ends(2)
	id := "rye-" + c.Info().ID
	if got := b.senders("X-Loaf"); !slices.Equal(got, []string{id, id, "l1"}) {
		t.Errorf("X-Loaf: %q", got)
	}
	if got := b.senders("X-Session-Id"); !slices.Equal(got, []string{"", "", "garden"}) {
		t.Errorf("X-Session-Id: %q", got)
	}
	if n := count(c.events(), func(r CommandResult) bool { return strings.Contains(r.Text, "[]") }); n != 1 {
		t.Errorf("the command had the variable:\n%s", script(c.events()))
	}
}
