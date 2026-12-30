package engine

import (
	"slices"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/view"
)

// The server can't use the reasoning that it gave. That alone is left out.
func TestReasoningThatTheServerCannotUse(t *testing.T) {
	for name, c := range map[string]struct {
		no   fake.Step
		want string
	}{
		"made elsewhere": {fake.HTTPError{Status: 400, Body: `{"error":{"code":"invalid_encrypted_content","message":"The encrypted content for item rs_1 could not be verified."}}`}, "0 0T 0T 0"},
		"not kept":       {fake.HTTPError{Status: 404, Body: `{"error":{"type":"invalid_request_error","message":"Item with id 'rs_1' not found. Items are not persisted when store is set to false."}}`}, "0 0T 0T 0"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, fake.Reply{fake.Thinking("Hm"), fake.Command{Command: "echo rye"}}, fake.Reply{fake.Text("Rye.")}, c.no, fake.Reply{fake.Text("Yes.")}, fake.Reply{fake.Text("Yes.")})
			b.elsewhere("responses", nil)
			chat := b.createSilent("high")
			chat.asks("Bake")
			chat.asks("Again") // proven, and then refused all the same
			if got := looks(b.posts()); got != c.want {
				t.Errorf("the requests had %s", got)
			}
			chat.asks("Again")
			if got := b.asked() + " " + b.efforts(); got != "RRRRR high|high|high|high|high" {
				t.Errorf("the requests were %s", got)
			}
			chat.closeAndCompare()
		})
	}
}

// A field that a server names is left out from then on.
func TestAServerLacksFields(t *testing.T) {
	b := newBakery(t, nil, slices.Repeat([]fake.Step{fake.Reply{fake.Thinking("Hm"), fake.Text("Yes.")}}, 3)...)
	b.edit(func(c *Connection) { c.API, c.Cache = APIResponses, CacheMinutes })
	b.silent(fake.Model{Efforts: []string{"high"}, Lacks: []string{"cache_control", "reasoning.summary"}})
	c := b.createSilent("high")
	c.asks("Bake")
	c.asks("Again")
	b.createSilent("high").asks("Bake")
	posts := b.posts()
	if len(posts) != 5 {
		t.Errorf("%d requests were sent", len(posts))
	}
	last := string(posts[len(posts)-1].Body)
	if strings.Contains(last, "cache_control") || strings.Contains(last, `"summary":"auto"`) || !strings.Contains(last, "reasoning.encrypted_content") || !strings.Contains(last, `"effort":"high"`) {
		t.Errorf("the last one is %s", last)
	}
	if _, o, _ := view.Picked(readLog(t, c.dir)); len(o.Without) != 2 {
		t.Errorf("the chat has the options %+v", o)
	}
}

// The user changes the API in the middle of a chat, and back again. Each gets its
// own reasoning back as it was, and the fake server checks that it fits.
func TestTheUserChangesTheAPI(t *testing.T) {
	b := newBakery(t, nil)
	c := b.create()
	c.Serve(newOven(nil))
	turns := map[API]int{}
	// From each to each.
	for i, over := range []API{APIMessages, APIResponses, APIChat, APIMessages, APIChat, APIResponses, APIMessages} {
		b.over(over)
		b.must(c.SetOptions(t.Context(), c.Options()))
		b.server.Add(fake.Reply{fake.Thinking("Hm"), fake.Text("Look"), fake.Command{Command: "echo rye"}, fake.Command{Command: "exit 2"}}, fake.Reply{fake.Thinking("So"), fake.Text("Yes.")})
		b.must(c.Send(t.Context(), Prompt{Text: "Bake", Images: []Image{{Type: "image/png", Data: []byte("a loaf")}}}))
		if end := c.ends(i + 1); end.How != "done" {
			t.Fatalf("over %s it ended as %+v, %v", over, end, end.Error)
		}
		body := string(b.last().Body)
		if got, want := len(aThought.FindAllString(body, -1)), 2*turns[over]+1; got != want {
			t.Errorf("turn %d over %s has reasoning %d times, not %d", i+1, over, got, want)
		}
		turns[over]++
	}
	if got := b.asked(); got != "MMRRCCMMCCRRMM" {
		t.Errorf("it was asked over %s", got)
	}
	c.closeAndCompare()
}

// A server that names its levels has told them, and one that takes no effort at
// all has told that. Neither is asked again in another chat.
func TestResponsesRefusesAnEffort(t *testing.T) {
	for name, c := range map[string]struct {
		takes []string
		want  []string
		sent  string
	}{
		"one of them": {[]string{"low", "high"}, []string{"low", "high"}, "max|high|high"},
		"all":         {nil, []string{}, "max|-|-"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, fake.Reply{fake.Text("Yes.")}, fake.Reply{fake.Text("Yes.")})
			b.over(APIResponses)
			b.silent(fake.Model{Efforts: c.takes})
			chat := b.createSilent("max")
			chat.asks("Bake")
			chat.asks("Again")
			if got := b.efforts(); got != c.sent {
				t.Errorf("the requests had %s", got)
			}
			if m := b.loaf(); !slices.Equal(m.Efforts, c.want) || m.Efforts == nil || m.EffortsFrom != FromRefusal {
				t.Errorf("then it is %+v", m)
			}
			if got := refusedEfforts(chat.closeAndCompare()); got != "max" {
				t.Errorf("the chat says that these were refused: %q", got)
			}
		})
	}
}

// A reply that is cut inside a call goes back without that call, and the turn
// goes on.
func TestResponsesIsCut(t *testing.T) {
	cut := fake.Reply{fake.Thinking("Hm"), fake.Text("One"), fake.Command{Command: "echo never"}, fake.Arguments(`{"command": "cat > a`), fake.Length}
	b := newBakery(t, nil, cut, fake.Reply{fake.Thinking("Oh"), fake.Command{Command: "echo short"}}, fake.Reply{fake.Text("Done.")})
	b.over(APIResponses)
	c := b.create()
	c.asks("Bake")
	got := told(c.closeAndCompare())
	if strings.Contains(got, "ended never") || !strings.Contains(got, "ended short") || !strings.HasSuffix(got, "reply end Done.\nend done") {
		t.Errorf("got\n%s", got)
	}
	if n := len(b.posts()); n != 3 {
		t.Errorf("%d requests were sent", n)
	}
}
