package deshi

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
)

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

// The vendor of the API gets no id, however its address is written.
func TestTheVendorGetsNoSession(t *testing.T) {
	sent := make(chan http.Header, 1)
	b := newBakery(t, func(c *Config) {
		c.HTTP = &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
			if strings.EqualFold(r.URL.Hostname(), "api.anthropic.com") {
				sent <- r.Header
				return &http.Response{StatusCode: http.StatusUnauthorized, Header: http.Header{}, Body: http.NoBody}, nil
			}
			return http.DefaultTransport.RoundTrip(r)
		})}
	})
	for _, address := range []string{"", "https://API.anthropic.com:443/"} {
		b.must(b.SaveConnection(Connection{Name: "vendor", API: APIMessages, BaseURL: address}))
		b.must(b.SetKey("vendor", []byte(secret)))
		s, err := b.Create(t.Context(), b.folder, Options{Connection: "vendor", Model: "baker-1"})
		b.must(err)
		c := b.watch(s)
		c.say("Bake")
		c.ends(1)
		if h := <-sent; h.Get("X-Session-Id") != "" || h.Get("X-Api-Key") == "" {
			t.Errorf("%q got %v", address, h)
		}
	}
}
