package deshi

import (
	"regexp"
	"slices"
	"strconv"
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
	}{
		"it names the longest": {nil, []fake.Step{badRequest("max_tokens: 32000 > 8192, which is the maximum allowed number of output tokens for loaf"), yes, yes}, "32000 8192 8192", "done"},
		"it names nothing":     {nil, []fake.Step{badRequest("max_tokens is too large"), badRequest("max_tokens is too large"), yes, yes}, "32000 16000 8000 8000", "done"},
		"it wants none":        {nil, []fake.Step{badRequest("max_tokens: no"), badRequest("max_tokens: no"), badRequest("max_tokens: no"), badRequest("max_tokens: no"), badRequest("max_tokens: no"), badRequest("what?"), badRequest("what?"), yes}, "", "failed"},
		"it is about the chat": {
			nil, slices.Repeat([]fake.Step{badRequest("input length and `max_tokens` exceed context limit: 180000 + 32000 > 200000")}, 9), "", "failed",
		},
		"the user has typed it": {
			func(c *Connection) { c.Limits = map[string]Limits{"loaf": {Output: 20_000}} },
			[]fake.Step{badRequest("max_tokens: 20000 > 8192"), badRequest("max_tokens: 20000 > 8192"), badRequest("max_tokens: 20000 > 8192"), yes}, "", "failed",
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
				if limits := b.loaf().Limits; limits.Output != 0 && limits.Output != 20_000 {
					t.Errorf("something was learned: %+v", limits)
				}
				return
			}
			b.createSilent("").asks("Bake")
			var sent []string
			for _, r := range b.posts() {
				sent = append(sent, string(maxTokens.FindSubmatch(r.Body)[1]))
			}
			if got := strings.Join(sent, " "); got != c.want {
				t.Errorf("the requests asked for %s", got)
			}
			if got := strconv.FormatInt(b.loaf().Limits.Output, 10); !strings.HasSuffix(c.want, got) {
				t.Errorf("then it is said to be %s", got)
			}
			chat.closeAndCompare()
		})
	}
}
