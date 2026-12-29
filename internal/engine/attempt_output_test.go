package engine

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
)

var maxTokens = regexp.MustCompile(`"max_tokens":(\d+)`)

// Nobody may know how long a model's replies can be, and Anthropic's API wants a
// number. The server's refusal helps, and it is remembered.
func TestALongestReplyIsRefused(t *testing.T) {
	yes := fake.Reply{fake.Text("Yes.")}
	for name, c := range map[string]struct {
		change func(*Connection)
		steps  []fake.Step
		want   string // the numbers of all requests, with those of another chat
		how    string
		limit  int64
	}{
		"it names the longest": {nil, []fake.Step{badRequest("max_tokens: 32000 > 8192, which is the maximum allowed number of output tokens for loaf"), yes, yes}, "32000 8192 8192", "done", 8192},
		"it names nothing":     {nil, []fake.Step{badRequest("max_tokens is too large"), badRequest("max_tokens is too large"), yes, yes}, "32000 16000 8000 8000", "done", 0},
		"it wants none":        {nil, []fake.Step{badRequest("max_tokens: no"), badRequest("max_tokens: no"), badRequest("max_tokens: no"), badRequest("max_tokens: no"), badRequest("max_tokens: no"), badRequest("what?"), badRequest("what?"), yes}, "", "failed", 0},
		"it is about the chat": {
			nil, slices.Repeat([]fake.Step{badRequest("input length and `max_tokens` exceed context limit: 180000 + 32000 > 200000")}, 9), "", "failed", 0,
		},
		"the user has typed it": {
			func(c *Connection) { c.Limits = map[string]Limits{"loaf": {Output: 20_000}} },
			[]fake.Step{badRequest("max_tokens: 20000 > 8192"), badRequest("max_tokens: 20000 > 8192"), badRequest("max_tokens: 20000 > 8192"), yes}, "", "failed", 20_000,
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, c.steps...)
			b.silent(fake.Model{Adaptive: true})
			if c.change != nil {
				b.edit(c.change)
			}
			chat := b.createSilent("")
			chat.say("Bake")
			if end := chat.ends(1); end.How != c.how {
				t.Fatalf("it ended as %+v, %v", end, end.Error)
			}
			if c.how == "failed" {
				if limits := b.loaf().Limits; limits.Output != c.limit {
					t.Errorf("something was learned: %+v", limits)
				}
				return
			}
			b.createSilent("").asks("Bake")
			if got := b.longest(); got != c.want {
				t.Errorf("the requests asked for %s", got)
			}
			// Only what the server has named is a limit of the model.
			if got := b.loaf().Limits.Output; got != c.limit {
				t.Errorf("then it is said to be %d", got)
			}
			for _, e := range chat.closeAndCompare() {
				if o, ok := e.Body.(OptionsChanged); ok && o.Limits.Output != 0 && o.Limits.Output != c.limit {
					t.Errorf("the chat says that it is %d", o.Limits.Output)
				}
			}
		})
	}
}

// longest gives the longest reply that each request asked for.
func (b *bakery) longest() string {
	var all []string
	for _, r := range b.posts() {
		all = append(all, string(maxTokens.FindSubmatch(r.Body)[1]))
	}
	return strings.Join(all, " ")
}

// A reply that is cut at a number of our own shows that it was too small. One that
// the server has cut by itself doesn't.
func TestAReplyIsCutAtOurNumber(t *testing.T) {
	const refused = "32000 16000 8000 4000 2000 1000"
	no := slices.Repeat([]fake.Step{badRequest("max_tokens is too large")}, 5)
	yes := fake.Reply{fake.Text("Yes.")}
	loaf := fake.Text(strings.Repeat("rye ", 1000))
	together := badRequest("input length and `max_tokens` exceed context limit: 3000 + 2000 > 4000")
	tooBig := fake.HTTPError{Status: 400, Body: `{"error":{"code":"context_length_exceeded","message":"too long"}}`}
	for name, c := range map[string]struct {
		steps []fake.Step
		how   string // the first turn ends
		want  string // the numbers after the refusals: of the first chat's two messages, and of another chat's
	}{
		"at the end":                  {[]fake.Step{fake.Reply{loaf, fake.Length}, yes, yes}, "length", "2000 2000"},
		"inside a call":               {[]fake.Step{fake.Reply{loaf, fake.Arguments(`{"comm`), fake.Length}, yes, yes, yes}, "done", "2000 2000 2000"},
		"twice":                       {[]fake.Step{fake.Reply{loaf, fake.Arguments(`{"comm`), fake.Length}, fake.Reply{loaf, loaf, fake.Arguments(`{"comm`), fake.Length}, yes, yes, yes}, "done", "2000 4000 4000 4000"},
		"more is refused":             {[]fake.Step{fake.Reply{loaf, fake.Length}, badRequest("max_tokens is too large"), yes, yes}, "length", "2000 1000 1000"},
		"more doesn't fit the window": {[]fake.Step{fake.Reply{loaf, fake.Length}, together, yes, yes}, "length", "2000 1000 1000"},
		"nor does it with a code":     {[]fake.Step{fake.Reply{loaf, fake.Length}, tooBig, yes, yes}, "length", "2000 1000 1000"},
		"the server's own limit":      {[]fake.Step{fake.Reply{fake.Text("rye"), fake.Length}, yes, yes}, "length", "1000 1000"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, slices.Concat(no, c.steps)...)
			b.silent(fake.Model{Adaptive: true})
			chat := b.createSilent("")
			chat.say("Bake")
			if end := chat.ends(1); end.How != c.how {
				t.Fatalf("it ended as %+v, %v", end, end.Error)
			}
			chat.asks("Go on")
			b.createSilent("").asks("Bake")
			if got := b.longest(); got != refused+" "+c.want {
				t.Errorf("the requests asked for %s", got)
			}
			if got := b.loaf().Limits.Output; got != 0 {
				t.Errorf("the model is said to write %d", got)
			}
			if n := count[Shrunk](chat.closeAndCompare(), nil); n != 0 {
				t.Error("the chat was made shorter")
			}
		})
	}
}
