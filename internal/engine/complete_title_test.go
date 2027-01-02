package engine

import (
	"bytes"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/afrase/deshi/fake"
)

func (b *bakery) completeAs(model, app string) (Answer, error) {
	b.t.Helper()
	return b.CompleteWithTitle(b.t.Context(), "work", model, titled, opening, app)
}

// The title is that of one call. Neither the next one nor a chat has it, and a list of
// models doesn't either.
func TestCompleteWithTitle(t *testing.T) {
	both(t, func(t *testing.T, over API) {
		t.Helper()
		b := newBakery(t, nil, yes, yes, yes, yes, yes)
		b.over(over)
		for _, app := range []string{"Bakery", "", "  ", " Rye & Söhne "} {
			answer, err := b.completeAs("baker-1", app)
			if err != nil || answer.Text != "Yes." {
				t.Errorf("as %q: got %+v, %v", app, answer, err)
			}
		}
		_, err := b.complete("baker-1")
		b.must(err)
		if got := b.senders("X-Title"); !slices.Equal(got, []string{"Bakery", "Deshi", "Deshi", "Rye & Söhne", "Deshi"}) {
			t.Errorf("app titles: %q", got)
		}
		// But for the title it is the request of Complete.
		posts := b.posts()
		first, last := posts[0], posts[len(posts)-1]
		first.Header.Del("X-Title")
		last.Header.Del("X-Title")
		if !bytes.Equal(first.Body, last.Body) || !maps.EqualFunc(first.Header, last.Header, slices.Equal) {
			t.Error("the title changed more than its header")
		}
		b.leavesNothing()
	})
}

func TestTheTitleStaysInItsCall(t *testing.T) {
	b := newBakery(t, nil, yes, yes, yes)
	chat := b.create()
	chat.asks("Bake")
	_, err := b.completeAs("baker-1", "Bakery")
	b.must(err)
	_, err = b.Refresh(t.Context(), "work")
	b.must(err)
	chat.asks("Slice")
	if got := b.senders("X-Title"); !slices.Equal(got, []string{"Deshi", "Bakery", "Deshi"}) {
		t.Errorf("app titles: %q", got)
	}
	for _, r := range b.server.Requests() {
		if got := r.Header.Get("X-Title"); len(r.Body) == 0 && got != "Deshi" {
			t.Errorf("%s was asked for as %q", r.Path, got)
		}
	}
}

// The user's own headers win over the title of a call, as over the usual one.
func TestTheConnectionWinsOverTheTitle(t *testing.T) {
	for name, c := range map[string]struct {
		headers map[string]string
		want    []string // nil: there is no such header
	}{
		"as it is written":     {map[string]string{"X-Title": "Oven"}, []string{"Oven"}},
		"in small letters":     {map[string]string{"x-title": "Oven"}, []string{"Oven"}},
		"in capitals":          {map[string]string{"X-TITLE": "Oven"}, []string{"Oven"}},
		"from a variable":      {map[string]string{"x-TiTlE": "${OVEN} 2"}, []string{"Rye 2"}},
		"removed":              {map[string]string{"X-Title": ""}, nil},
		"removed, small":       {map[string]string{"x-title": ""}, nil},
		"needs a chat":         {map[string]string{"X-Title": "${DESHI_SESSION}"}, []string{"Bakery"}},
		"is about another one": {map[string]string{"X-Titles": "Oven"}, []string{"Bakery"}},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, func(c *Config) { c.Env = func(string) []string { return []string{"OVEN=Rye"} } }, overloaded, yes)
			b.edit(func(conn *Connection) { conn.Headers = maps.Clone(c.headers) })
			_, err := b.completeAs("baker-1", "Bakery")
			b.must(err)
			if n := len(b.posts()); n != 2 {
				t.Errorf("it took %d requests", n)
			}
			for _, r := range b.posts() {
				if got := r.Header.Values("X-Title"); !slices.Equal(got, c.want) {
					t.Errorf("app title: %q", got)
				}
			}
			if conn, err := b.connections.Get("work"); err != nil || !maps.Equal(conn.Headers, c.headers) {
				t.Errorf("the connection's own headers changed, %v", err)
			}
		})
	}
}

// Whatever makes a completion go out again, it has its title each time.
func TestTheTitleOfEachTry(t *testing.T) {
	no := fake.HTTPError{Status: 401, Body: "no"}
	for name, c := range map[string]struct {
		prepare func(*bakery)
		steps   []fake.Step
		model   string
		asked   string
	}{
		"a busy server and a break": {nil, []fake.Step{overloaded, fake.Reply{fake.Text("Me"), fake.Break{}}, yes}, "baker-1", "MMM"},
		"the other form of the key": {nil, []fake.Step{no, yes}, "baker-1", "MM"},
		"a refused effort and another API": {func(b *bakery) {
			b.elsewhere(APIChat, nil)
			b.edit(func(c *Connection) { c.Models = map[string]Said{"loaf": {Efforts: []string{"low", "high"}}} })
		}, []fake.Step{yes}, "loaf", "RMCC"},
		"a refused limit": {func(b *bakery) { b.over(APIResponses) }, []fake.Step{
			fake.HTTPError{Status: 400, Body: `{"error":{"code":"unknown_parameter","message":"Unknown parameter: 'max_output_tokens'."}}`}, yes,
		}, "baker-1", "RR"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, c.steps...)
			if c.prepare != nil {
				c.prepare(b)
			}
			answer, err := b.completeAs(c.model, "Bakery")
			if err != nil || answer.Text != "Yes." {
				t.Errorf("got %+v, %v", answer, err)
			}
			if got := b.asked(); got != c.asked {
				t.Errorf("it was asked over %s", got)
			}
			if got := b.senders("X-Title"); !slices.Equal(got, slices.Repeat([]string{"Bakery"}, len(c.asked))) {
				t.Errorf("app titles: %q", got)
			}
			b.leavesNothing()
		})
	}
}

// Calls at the same time share the harness and the connection, but no title. The race
// detector finds what one would write for the others to read.
func TestTitlesAtTheSameTime(t *testing.T) {
	want := map[string]string{"rye loaf": "Bakery", "oat loaf": "Mill", "bun": "Oven", "roll": "Deshi"} // by the text
	b := newBakery(t, nil, slices.Repeat([]fake.Step{yes}, len(want))...)
	b.edit(func(c *Connection) { c.Headers = map[string]string{"X-Team": "rye"} })
	var running sync.WaitGroup
	for text, app := range want {
		if app == "Deshi" {
			app = ""
		}
		running.Go(func() {
			if _, err := b.CompleteWithTitle(t.Context(), "work", "baker-1", titled, text, app); err != nil {
				t.Errorf("%s: %v", text, err)
			}
		})
	}
	running.Wait()
	if n := len(b.posts()); n != len(want) {
		t.Errorf("it took %d requests", n)
	}
	for _, r := range b.posts() {
		for text, app := range want {
			if got := r.Header.Get("X-Title"); strings.Contains(string(r.Body), `"`+text+`"`) && got != app {
				t.Errorf("%s went out as %q, not %q", text, got, app)
			}
		}
	}
}

// Also at its ends, where net/http would only trim it.
func TestATitleThatIsNoHeader(t *testing.T) {
	b := newBakery(t, nil)
	for _, app := range []string{
		"Bakery\r\nX-Api-Key: stale", "Rye\tbread", "Rye\x00", "Bakery\n", "Bakery\r", "Bakery\r\n", "\nBakery", "Bakery\t", "\r\n", " \n",
	} {
		answer, err := b.completeAs("baker-1", app)
		if err == nil || !strings.Contains(err.Error(), "the title has a line break") || answer != (Answer{}) {
			t.Errorf("%q: got %+v, %v", app, answer, err)
		}
	}
	if n := len(b.posts()); n != 0 {
		t.Errorf("%d requests were sent", n)
	}
}

func TestTheTitleOnAPlan(t *testing.T) {
	b, o := planned(t, overloaded, yes)
	o.Do(func() { o.NoTools = true })
	o.Expire(false) // so the sign-in is renewed on the way
	before := len(o.API.Requests())
	_, err := b.CompleteWithTitle(t.Context(), plan, "baker-1", titled, opening, "Bakery")
	b.must(err)
	sent := o.API.Requests()[before:]
	if len(sent) != 2 {
		t.Errorf("it took %d requests", len(sent))
	}
	for _, r := range sent {
		if got := r.Header.Get("X-Title"); got != "Bakery" {
			t.Errorf("app title: %q", got)
		}
	}
}
