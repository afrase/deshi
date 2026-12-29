package engine

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/mcp/mcptest"
	"github.com/afrase/deshi/internal/notes"
)

// Whole chats with MCP servers that break, forget and change, while the user
// edits their file, stops, goes back and forks. No call may reach a server twice.
func TestRandomServers(t *testing.T) {
	seeds := []uint64{*seedFlag}
	if *seedFlag == 0 {
		start := uint64(time.Now().UnixNano())
		t.Logf("the first seed is %d", start)
		seeds = []uint64{start, start + 1, start + 2}
	}
	for _, seed := range seeds {
		t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
			b := larder(t, nil)
			g := &customer{chat: b.create(), rng: rand.New(rand.NewPCG(seed, 0))} //nolint:gosec // it has to give the same again
			g.stalls = append(g.stalls, g.stall("mill", MCPLocal), g.stall("shop", MCPRemote), g.stall("barn", MCPRemote))
			for range 12 {
				g.change()
				g.turn()
				g.check()
				switch g.rng.IntN(6) {
				case 0:
					g.back()
				case 1:
					fork := g.fork(0, "")
					b.must(g.Close(t.Context()))
					g.chat = fork
				case 2:
					g.compact("", true)
					g.wait("quiet chat", func([]Event) bool { return g.quiet() })
				}
			}
			b.must(g.Close(t.Context()))
			for _, s := range g.stalls {
				if n, over := s.journal.Count("start"), s.journal.Count("no more input")+s.died; s.web == nil && n != over {
					t.Errorf("%s was started %d times and ended %d times", s.entry.Name, n, over)
				}
			}
		})
	}
}

// customer talks to a chat at random.
type customer struct {
	*chat

	rng    *rand.Rand
	stalls []*stall
	n      int
}

// stall is a server and whether it is in the file.
type stall struct {
	entry   MCPServer
	web     *mcptest.Server // nil for a program
	journal *mcptest.Journal
	there   bool
	died    int
}

func (g *customer) stall(name string, kind MCPKind) *stall {
	if kind == MCPLocal {
		entry, journal := program(g.b.t, name, mcptest.Script{Era: "old"})
		return &stall{entry: entry, journal: journal}
	}
	entry, web, journal := address(g.b.t, name, mcptest.Script{Era: "old", Sessions: true})
	return &stall{entry: entry, web: web, journal: journal}
}

// change does something to the servers and to their file.
func (g *customer) change() {
	for _, s := range g.stalls {
		switch what := g.rng.IntN(7); {
		case what < 2 && !s.there:
			g.b.must(g.b.SaveMCPServer(s.entry))
			s.there = true
		case what == 2 && s.there:
			g.b.must(g.b.DeleteMCPServer(s.entry.Name))
			s.there = false
		case what == 3 && s.there:
			s.entry.Args = append(s.entry.Args, "-again")
			if s.web != nil {
				s.entry.Args, s.entry.URL = nil, s.entry.URL+"/again"
			}
			g.b.must(g.b.SaveMCPServer(s.entry))
		case what == 4 && s.web != nil:
			s.web.Forget()
		case what == 5 && s.web != nil:
			s.web.Change()
		}
	}
}

func (g *customer) call() fake.Part {
	g.n++
	server := g.stalls[g.rng.IntN(len(g.stalls))].entry.Name
	switch g.rng.IntN(8) {
	case 0:
		return asksFor(server, "die", `{}`)
	case 1:
		return asksFor(server, "fail", `{}`)
	case 2:
		return uses(fmt.Sprintf(`{"server":%q}`, server))
	case 3:
		return fake.Command{Command: "echo rye"}
	default:
		return echoes(server, fmt.Sprintf("loaf %d", g.n))
	}
}

func (g *customer) turn() {
	waits := false
	for range g.rng.IntN(3) {
		reply := fake.Reply{fake.Thinking("Hm")}
		for range 1 + g.rng.IntN(3) {
			reply = append(reply, g.call())
		}
		g.b.server.Add(reply)
	}
	if shop := g.stalls[1]; shop.there && g.rng.IntN(4) == 0 {
		waits = true
		g.n++ // the first call finds out if the server has forgotten the chat
		g.b.server.Add(fake.Reply{echoes("shop", fmt.Sprintf("loaf %d", g.n)), asksFor("shop", "wait", `{}`), g.call()})
	} else {
		g.b.server.Add(yes)
	}
	var before int64
	g.do(func() { before = g.live.last() })
	g.say("Bake")
	if waits {
		g.wait("a call that waits", func(events []Event) bool {
			return slices.ContainsFunc(events, func(e Event) bool {
				c, ok := e.Body.(CommandStarted)
				return ok && c.Tool == "wait" && e.N > before
			})
		})
		g.b.must(g.Stop(g.b.t.Context()))
	}
	g.wait("quiet chat", func([]Event) bool { return g.quiet() })
}

func (g *customer) back() {
	var inputs []int64
	for _, e := range g.history() {
		if in, ok := e.Body.(Input); ok && in.Text != "" {
			inputs = append(inputs, e.N)
		}
	}
	if len(inputs) > 1 {
		g.rewind(inputs[1+g.rng.IntN(len(inputs)-1)])
	}
}

// check compares the log with what the servers were asked.
func (g *customer) check() {
	t := g.b.t
	t.Helper()
	records := readLog(t, g.dir)
	open, ended, asked := map[string]log.Call{}, map[string]bool{}, map[string]bool{}
	for _, r := range records {
		switch b := r.Body.(type) {
		case log.Reply:
			for _, c := range b.Calls {
				open[c.Call] = c
			}
		case log.Command:
			asked[echoOf(open[b.Call])] = true
		case log.Result:
			c, ok := open[b.Call]
			if !ok {
				t.Fatalf("%s has a result too many", b.Call)
			}
			delete(open, b.Call)
			if text := echoOf(c); text != "" && b.How == log.HowEnded {
				ended[text] = true
			}
		default:
		}
	}
	if len(open) > 0 {
		t.Fatalf("these have no result: %v", open)
	}
	came := map[string]int{}
	for _, s := range g.stalls {
		s.died = s.journal.Count("call die")
		for _, line := range s.journal.Lines() {
			if text, ok := strings.CutPrefix(line, "echo "); ok {
				came[text]++
			}
		}
	}
	for text, n := range came {
		if n > 1 || !asked[text] {
			t.Fatalf("%q came %d times, and that is in the log: %v", text, n, asked[text])
		}
	}
	for text := range ended {
		if came[text] != 1 {
			t.Fatalf("%q came %d times, and has a result", text, came[text])
		}
	}
	var want []string
	for _, s := range g.stalls {
		if s.there {
			want = append(want, s.entry.Name)
		}
	}
	slices.Sort(want)
	if got := slices.Sorted(maps.Keys(notes.KnownOn(records).Servers)); !slices.Equal(got, want) {
		t.Fatalf("the model knows of %q, not %q", got, want)
	}
}

// echoOf gives what a call wants echoed, "" for another call.
func echoOf(c log.Call) string {
	var input struct{ Arguments struct{ Text string } }
	_ = json.Unmarshal(c.Input, &input) // then it has none
	return input.Arguments.Text
}
