package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/notes"
)

// Whole chats with calls to servers that do all that servers may do, while the
// user stops, steers, changes the servers and goes back. TestRandomChats plays
// more of what a log may hold, but starts nothing.
func TestRandomCalls(t *testing.T) { both(t, testRandomCalls) }

func testRandomCalls(t *testing.T, over API) {
	seeds := []uint64{*seedFlag}
	if *seedFlag == 0 {
		start := uint64(time.Now().UnixNano())
		t.Logf("the first seed is %d", start)
		seeds = []uint64{start, start + 1, start + 2}
	}
	for _, seed := range seeds {
		t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
			b := newBakery(t, nil)
			b.over(over)
			g := &guest{
				chat: b.create(), hangs: make(chan string, 100), called: map[string]int{},
				rng: rand.New(rand.NewPCG(seed, 0)), //nolint:gosec // it has to give the same again
			}
			g.change()
			for range 15 {
				g.turn()
				g.check()
				switch g.rng.IntN(6) {
				case 0:
					g.change()
				case 1:
					g.back()
				case 2:
					g.compact("", true)
				case 3:
					fork := g.fork(0, "")
					g.b.must(g.Close(t.Context()))
					g.chat = fork
					g.change()
				}
				g.b.must(g.idle(t.Context()))
			}
		})
	}
}

// guest talks to a chat at random.
type guest struct {
	*chat

	rng     *rand.Rand
	servers []*oven
	n       int
	hangs   chan string // gets the name of a tool that waits

	mu     sync.Mutex
	called map[string]int // how often a server got each call
}

// idle returns when no turn runs.
func (g *guest) idle(ctx context.Context) error {
	for {
		var over chan struct{}
		g.do(func() {
			if g.chat.turn != nil {
				over = g.chat.turn.over
			}
		})
		if over == nil {
			return nil
		}
		select {
		case <-over:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// change gives the chat other servers.
func (g *guest) change() {
	g.servers = nil
	var all []ToolServer
	for _, name := range []string{"barn", "mill", "oven"} {
		if g.rng.IntN(4) == 0 {
			continue
		}
		server := newOven(nil)
		server.name, server.about = name, fmt.Sprintf("It has %d doors", g.rng.IntN(3))
		server.tools = []Tool{bakeTool, {Name: "ask", Asks: true}, {Name: "wait"}}
		g.servers = append(g.servers, server)
		all = append(all, &counted{server, g})
	}
	g.Serve(all...)
}

// counted does what a call's arguments say.
type counted struct {
	*oven

	g *guest
}

func (c *counted) Call(ctx context.Context, tool string, arguments json.RawMessage) (ToolResult, error) {
	c.g.mu.Lock()
	c.g.called[string(arguments)]++
	c.g.mu.Unlock()
	var asked struct{ Loaves int }
	if err := json.Unmarshal(arguments, &asked); err != nil {
		return ToolResult{}, err
	}
	switch does := asked.Loaves % 7; {
	case tool == "wait" || tool == "ask" && does < 5:
		c.g.hangs <- tool
		<-ctx.Done()
		return ToolResult{}, ctx.Err()
	case does == 0:
		return ToolResult{Text: strings.Repeat("rye ", 50_000), Failed: true}, nil
	case does == 1:
		return ToolResult{}, errors.New("no power")
	case does == 2:
		panic("crumbs")
	case does == 3:
		return ToolResult{Images: []Image{png(string(arguments)), {Data: []byte("text")}}}, nil
	default:
		return ToolResult{Text: "Baked."}, nil
	}
}

func (g *guest) call() fake.Part {
	g.n++
	if g.rng.IntN(4) == 0 {
		return fake.Command{Command: "echo rye"}
	}
	input := map[string]any{"server": []string{"barn", "mill", "oven", "shed"}[g.rng.IntN(4)]}
	if g.rng.IntN(8) > 0 {
		input["tool"] = []string{"bake", "bake", "bake", "ask", "wait", "slice"}[g.rng.IntN(6)]
	}
	if g.rng.IntN(6) > 0 {
		input["arguments"] = map[string]any{"loaves": g.n}
	}
	if g.rng.IntN(15) == 0 {
		input["arguments"] = "none"
	}
	data, err := json.Marshal(input)
	g.b.must(err)
	return uses(string(data))
}

// turn lets the model work, and helps out where a server hangs.
func (g *guest) turn() {
	t := g.b.t
	t.Helper()
	for range g.rng.IntN(4) {
		reply := fake.Reply{fake.Thinking("Hm")}
		for range 1 + g.rng.IntN(3) {
			reply = append(reply, g.call())
		}
		g.b.server.Add(reply)
		if g.rng.IntN(5) == 0 {
			g.b.server.Add(badRequest("no image"), badRequest("no image"))
		}
	}
	g.b.server.Add(fake.Reply{fake.Text("Yes.")}, fake.Reply{fake.Text("Yes.")}, fake.Reply{fake.Text("Yes.")})
	for len(g.hangs) > 0 {
		<-g.hangs // it was stopped meanwhile
	}
	g.say("Bake")
	over := make(chan error, 1)
	go func() { over <- g.idle(t.Context()) }()
	var steers sync.WaitGroup
	defer steers.Wait()
	for {
		select {
		case err := <-over:
			g.b.must(err)
			return
		case tool := <-g.hangs:
			if tool == "wait" || g.rng.IntN(3) == 0 {
				g.b.must(g.Stop(t.Context()))
				continue
			}
			steers.Go(func() {
				if _, err := g.Steer(t.Context(), Prompt{Text: "No."}); err != nil {
					t.Error(err)
				}
			})
		}
	}
}

// back goes to before one of the messages.
func (g *guest) back() {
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

// check looks at the whole log: every call has one result, none was made twice
// or without a record, and the model knows the servers as they are.
func (g *guest) check() {
	t := g.b.t
	t.Helper()
	records := readLog(t, g.dir)
	open, asked := map[string]bool{}, map[string]bool{}
	inputs := map[string]log.Call{}
	for _, r := range records {
		switch b := r.Body.(type) {
		case log.Reply:
			for _, c := range b.Calls {
				open[c.Call], inputs[c.Call] = true, c
			}
		case log.Command:
			if b.Server != "" {
				var input struct{ Arguments json.RawMessage }
				g.b.must(json.Unmarshal(inputs[b.Call].Input, &input))
				asked[string(input.Arguments)] = true
			}
		case log.Result:
			if !open[b.Call] {
				t.Fatalf("%s has a result too many", b.Call)
			}
			delete(open, b.Call)
		default:
		}
	}
	if len(open) > 0 {
		t.Fatalf("these have no result: %v", open)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for arguments, n := range g.called {
		if n > 1 || !asked[arguments] {
			t.Fatalf("%s was called %d times, and that is in the log: %v", arguments, n, asked[arguments])
		}
	}
	known := notes.KnownOn(records).Servers
	names := slices.Sorted(maps.Keys(known))
	var want []string
	for _, server := range g.servers {
		want = append(want, server.name)
		about, tools, err := server.Tools(t.Context())
		g.b.must(err)
		tools = []Tool{tools[1], tools[0], tools[2]} // sorted
		state := (&offer{name: server.name, about: about, tools: tools, listed: true}).told()
		if known[server.name] != state {
			t.Fatalf("the model knows %+v of %s, not %+v", known[server.name], server.name, state)
		}
	}
	if !slices.Equal(names, want) {
		t.Fatalf("the model knows of %q, not %q", names, want)
	}
}
