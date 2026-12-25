package deshi

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
)

// gate is a gateway in front of the server.
type gate struct {
	mu   sync.Mutex
	says func(what string, size int) (status int, words string) // 0 lets a request through; nil: all
	came []string                                               // each request with its status
}

// what tells of a request what it has: T the field for thinking, E an effort, s
// thinking of the model. "half" is without old outputs, "cut" asks for a
// summary, "anew" goes on from a compaction.
func what(body string) string {
	var has strings.Builder
	for _, part := range [][2]string{
		{"T", `"thinking":{"type":"adaptive"`}, {"E", `"output_config"`}, {"s", `"signature"`},
		{" half", "taken out to save room"}, {" cut", "about to be cut down"}, {" anew", `<note kind=\"summary`},
	} {
		if strings.Contains(body, part[1]) {
			has.WriteString(part[0])
		}
	}
	return strings.TrimSpace(has.String())
}

func (g *gate) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != http.MethodPost {
		return http.DefaultTransport.RoundTrip(r)
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	has := what(string(body))
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.says != nil {
		if status, words := g.says(has, len(body)); status != 0 {
			g.came = append(g.came, strings.TrimSpace(has+" "+strconv.Itoa(status)))
			return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(words)), Request: r}, nil
		}
	}
	r = r.Clone(r.Context())
	r.Body = io.NopCloser(strings.NewReader(string(body)))
	g.came = append(g.came, strings.TrimSpace(has+" ok"))
	return http.DefaultTransport.RoundTrip(r)
}

// set says what is let through from now on.
func (g *gate) set(says func(what string, size int) (int, string)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.says, g.came = says, nil
}

// requests gives what came since set, with a count for the same in a row.
func (g *gate) requests() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	var all []string
	for rest := g.came; len(rest) > 0; {
		n := slices.IndexFunc(rest, func(r string) bool { return r != rest[0] })
		if n < 0 {
			n = len(rest)
		}
		line := rest[0]
		if n > 1 {
			line = strconv.Itoa(n) + " x " + line
		}
		all, rest = append(all, line), rest[n:]
	}
	return strings.Join(all, " | ")
}

// gated is a bakery behind a gate, with a silent model that takes all.
func gated(t *testing.T, script ...fake.Step) (*bakery, *gate) {
	t.Helper()
	g := &gate{}
	b := newBakery(t, func(c *Config) { c.HTTP = &http.Client{Transport: g} }, script...)
	b.silent(all)
	return b, g
}

// cutAt opens the chat again as a crash after its record n would have left it.
func (c *chat) cutAt(n int) *chat {
	t := c.b.t
	t.Helper()
	c.b.must(c.Close(t.Context()))
	file := filepath.Join(c.dir, "log.jsonl")
	data, err := os.ReadFile(file)
	c.b.must(err)
	lines := bytes.SplitAfter(data, []byte("\n"))
	c.b.must(os.WriteFile(file, bytes.Join(lines[:n], nil), 0o600))
	s, err := c.b.Open(t.Context(), c.id)
	c.b.must(err)
	return c.b.watch(s)
}

// refuses says no to requests that have one of these.
func refuses(status int, words, parts string) func(string, int) (int, string) {
	return func(what string, _ int) (int, string) {
		if strings.ContainsAny(what, parts) {
			return status, words
		}
		return 0, ""
	}
}

// Thinking that the server gives and doesn't take back is in the chat again
// after a rewind, in a fork of an earlier point, and if a crash came before the
// record that leaves it out. The field for it is not sent any more by then.
func TestThinkingThatIsOnlyCarried(t *testing.T) {
	const bad = "Bad request"
	for name, c := range map[string]struct {
		status int
		words  string
		want   string
	}{
		"400":          {400, bad, "Es 400 | E ok"},
		"400, by name": {400, "no thinking, please", "Es 400 | E ok"},
		"404":          {404, bad, "Es 404 | E ok"},
		"500":          {500, bad, "8 x Es 500 | E ok"},
	} {
		noThinking := refuses(c.status, c.words, "s")
		// begin makes a chat that has found out about it in its second turn.
		begin := func(t *testing.T) (*bakery, *gate, *chat) {
			t.Helper()
			b, g := gated(t, fake.Reply{fake.Command{Command: "printf '%2000d\\nrye' 1"}}, fake.Reply{fake.Thinking("Hm"), fake.Text("Baked.")})
			chat := b.createSilent("max")
			chat.say("Bake")
			chat.ends(1)
			g.set(noThinking)
			for range 5 {
				b.server.Add(fake.Reply{fake.Text("Sliced.")})
			}
			chat.say("Slice it")
			if end := chat.ends(2); end.How != "done" {
				t.Fatalf("it ended as %+v, %v", end, end.Error)
			}
			g.set(noThinking)
			return b, g, chat
		}
		check := func(t *testing.T, g *gate, end TurnEnded) {
			t.Helper()
			if end.How != "done" {
				t.Errorf("it ended as %+v, %v", end, end.Error)
			}
			if got := g.requests(); got != c.want {
				t.Errorf("got  %s\nwant %s", got, c.want)
			}
		}
		t.Run(name+", a rewind", func(t *testing.T) {
			_, g, chat := begin(t)
			chat.rewind(find(t, chat.history(), says("Slice it")))
			chat.say("Slice it thin")
			check(t, g, chat.ends(3))
			g.set(noThinking)
			chat.say("And again")
			chat.ends(4)
			if got := g.requests(); got != "E ok" {
				t.Errorf("then came %s", got)
			}
			if n := count(chat.history(), func(s Shrunk) bool { return s.Outputs > 0 }); n != 0 {
				t.Error("outputs were taken out")
			}
		})
		t.Run(name+", a fork", func(t *testing.T) {
			_, g, chat := begin(t)
			fork := chat.fork(find(t, chat.history(), says("Slice it")), "")
			fork.say("Slice it thin")
			check(t, g, fork.ends(2))
		})
		t.Run(name+", a question", func(t *testing.T) {
			_, g, chat := begin(t)
			chat.rewind(find(t, chat.history(), says("Slice it")))
			if answer, err := chat.Ask(t.Context(), question); err != nil || answer.Text != "Sliced." {
				t.Errorf("got %+v, %v", answer, err)
			}
			check(t, g, TurnEnded{How: "done"})
		})
		t.Run(name+", a crash", func(t *testing.T) {
			b, g, chat := begin(t)
			i := slices.IndexFunc(readLog(t, chat.dir), func(r log.Record) bool { _, ok := r.Body.(log.Shrink); return ok })
			crashed := chat.cutAt(i)
			b.must(crashed.Continue(t.Context()))
			check(t, g, crashed.ends(3))
		})
	}
}

// A chat that is long for the silent model it moves to, behind a gateway that
// refuses a field, the size, or both.
func TestAFieldAndTheSize(t *testing.T) {
	const thinking, bad = "thinking is not supported", "Bad request"
	for name, c := range map[string]struct {
		window int64
		says   func(what string, large bool) (int, string)
		want   string
		asked  string // the same for a question
		logs   string // what was changed in the chat
	}{
		"over the window by our estimate": {
			2000, func(what string, _ bool) (int, string) { return refuses(400, thinking, "T")(what, 0) },
			"TE cut 400 | E cut ok | E anew ok", "TE 400 | E ok", "options compact",
		},
		"too big, and then the field": {
			0, func(what string, large bool) (int, string) {
				if large {
					return 413, "too large"
				}
				return refuses(400, thinking, "T")(what, 0)
			},
			"TE 413 | TE half 400 | E half ok", "TE 413 | TE half 400 | E half ok", "options shrink",
		},
		"both in the same words": {
			0, func(what string, large bool) (int, string) {
				if large {
					return 400, bad
				}
				return refuses(400, bad, "T")(what, 0)
			},
			"TE 400 | E 400 | 400 | TE half 400 | E half ok", "TE 400 | E 400 | 400 | TE half 400 | E half ok", "options shrink",
		},
		"the same for both fields": {
			0, func(what string, large bool) (int, string) {
				if large {
					return 400, bad
				}
				return refuses(400, bad, "TE")(what, 0)
			},
			"TE 400 | E 400 | 400 | TE half 400 | E half 400 | half ok",
			"TE 400 | E 400 | 400 | TE half 400 | E half 400 | half ok", "options shrink",
		},
		"half is too much as well": {
			0, func(what string, large bool) (int, string) {
				switch {
				case large:
					return 413, "too large"
				case strings.Contains(what, "half"):
					return 400, bad
				default:
					return refuses(400, bad, "T")(what, 0)
				}
			},
			"TE 413 | TE half 400 | E half 400 | half 400 | TE anew 400 | E anew ok",
			"TE 413 | TE half 400 | E half 400 | half 400", "compact options",
		},
	} {
		t.Run(name, func(t *testing.T) {
			b, g := gated(t)
			if c.window > 0 {
				b.typeSize(c.window)
			}
			chat := b.filledChat()
			posts := b.posts()
			most := len(posts[len(posts)-1].Body) * 8 / 10
			b.must(chat.SetOptions(t.Context(), Options{Connection: "work", Model: "loaf", Effort: "max"}))
			for range 3 {
				b.server.Add(fake.Reply{fake.Text("Yes.")})
			}
			says := func(what string, size int) (int, string) { return c.says(what, size > most) }

			g.set(says)
			if answer, err := chat.Ask(t.Context(), question); (answer.Text == "Yes.") != strings.HasSuffix(c.asked, "ok") {
				t.Errorf("got %+v, %v", answer, err)
			}
			if got := g.requests(); got != c.asked {
				t.Errorf("a question\ngot  %s\nwant %s", got, c.asked)
			}
			g.set(says)
			chat.say("Are you there?")
			if end := chat.ends(7); end.How != "done" {
				t.Errorf("it ended as %+v, %v", end, end.Error)
			}
			if got := g.requests(); got != c.want {
				t.Errorf("a turn\ngot  %s\nwant %s", got, c.want)
			}
			var logs []string
			events := chat.closeAndCompare()
			start := slices.IndexFunc(events, func(e Event) bool { s, ok := e.Body.(TurnStarted); return ok && s.Turn == 7 })
			for _, e := range events[start:] {
				switch e.Body.(type) {
				case OptionsChanged, Shrunk, Compacted:
					logs = append(logs, e.Body.event())
				default:
				}
			}
			if got := strings.Join(logs, " "); got != c.logs {
				t.Errorf("the chat has %s, want %s", got, c.logs)
			}
		})
	}
}

// What one chat finds out counts for all others, so only what was shown does.
// If thinking goes on a guess and the effort has to go too, thinking may have
// been fine.
func TestWhatIsLearned(t *testing.T) {
	const level = "Thinking level MAX is not supported for this model. Please retry with other thinking level."
	for name, c := range map[string]struct {
		says   map[string]string // the words of the refusals
		want   string
		thinks bool // thinking is still tried
	}{
		"the effort, in odd words":            {map[string]string{"TE": "what?", "E": "what?"}, "TE 400 | E 400 | ok", true},
		"the effort by name, after a guess":   {map[string]string{"TE": "what?", "E": "no effort"}, "TE 400 | E 400 | ok", true},
		"the effort by name, then a guess":    {map[string]string{"TE": "no effort", "T": "what?"}, "TE 400 | T 400 | ok", false},
		"thinking by name, then the effort":   {map[string]string{"TE": "no thinking", "E": "what?"}, "TE 400 | E 400 | ok", false},
		"the effort, as a thinking level":     {map[string]string{"TE": level, "E": level}, "TE 400 | T ok", true},
		"the same, of a vague gateway":        {map[string]string{"TE": "thinking: bad", "E": "thinking: bad"}, "TE 400 | E 400 | ok", true},
		"thinking by name, after wrong words": {map[string]string{"TE": "thinking and effort", "E": "no effort"}, "TE 400 | E 400 | ok", false},
	} {
		t.Run(name, func(t *testing.T) {
			b, g := gated(t, fake.Reply{fake.Text("Baked.")}, fake.Reply{fake.Text("Sliced.")})
			g.set(func(what string, _ int) (int, string) {
				if words, ok := c.says[what]; ok {
					return 400, words
				}
				return 0, ""
			})
			chat := b.createSilent("max")
			chat.say("Bake")
			chat.ends(1)
			if m := b.loaf(); (m.Adaptive == nil) != c.thinks || slices.Contains(m.Efforts, "max") {
				t.Errorf("it learned %+v", m)
			}
			other := b.createSilent("")
			other.say("Slice")
			other.ends(1)
			want := c.want + " | ok"
			if c.thinks {
				want = c.want + " | T ok"
			}
			if got := strings.NewReplacer("2 x ok", "ok | ok", "2 x T ok", "T ok | T ok").Replace(g.requests()); got != want {
				t.Errorf("got  %s\nwant %s", got, want)
			}
		})
	}
}
