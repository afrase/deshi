package engine

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
)

func pruning(args string) fake.Part {
	return uses(`{"server":"oven","tool":"prune_context","arguments":` + args + `}`)
}

// Every adapter keeps the call and its matching result. Messages with
// signed thinking finishes the current exchange on its original prefix.
func TestPruneContext(t *testing.T) { both(t, testPruneContext) }

func testPruneContext(t *testing.T, over API) {
	whole := strings.Repeat("breadcrumbs ", 500)
	b := newBakery(t, nil,
		fake.Reply{fake.Thinking("First"), uses(`{"server":"oven","tool":"clean","arguments":{}}`), fake.Command{Command: "echo wheat"}},
		fake.Reply{fake.Thinking("Check"), pruning(`{}`)},
		fake.Reply{fake.Thinking("Enough"), pruning(`{"calls":["c1"]}`)},
		fake.Reply{fake.Thinking("Ready"), fake.Text("Clean.")},
		fake.Reply{fake.Text("I remember.")}, fake.Reply{fake.Text("Again.")})
	b.over(over)
	c := b.create()
	o := newOven(func(context.Context, string) (ToolResult, error) { return ToolResult{Text: whole}, nil })
	o.change("Bakery", cleanTool, PruneContextTool())
	c.Serve(o)
	c.asks("Sweep the floor")
	if end := c.ends(1); end.How != "done" {
		t.Fatalf("first turn: %v", end.Error)
	}
	posts := b.posts()
	if len(posts) != 4 || !bytes.Contains(posts[2].Body, []byte("c1 5")) || !bytes.Contains(posts[2].Body, []byte("oven clean")) {
		t.Fatalf("no list of eligible outputs: %s", told(c.events()))
	}
	if still := bytes.Contains(posts[3].Body, []byte(whole)); still != (over == APIMessages) {
		t.Errorf("still present mid-turn: %v", still)
	}
	events := c.closeAndCompare()
	if count(events, func(e Shrunk) bool { return e.Why == ShrinkByModel && e.Outputs == 1 }) != 1 || count(events, func(r CommandResult) bool { return strings.HasPrefix(r.Text, whole) }) != 1 || len(o.called()) != 1 {
		t.Fatal("the original result and one shrink must both survive replay; only clean runs on the host")
	}
	data, err := os.ReadFile(filepath.Join(c.dir, "out", "c1.txt"))
	b.must(err)
	if string(data) != whole {
		t.Fatal("pruning changed the file")
	}
	s, err := b.Open(t.Context(), c.Info().ID)
	b.must(err)
	c = b.watch(s)
	c.asks("Remember?")
	body := string(b.last().Body)
	if strings.Contains(body, whole) || !strings.Contains(body, "$DESHI_CHAT/out/c1.txt") || !strings.Contains(body, "Sweep the floor") || !strings.Contains(body, "wheat") || !strings.Contains(body, "Clean.") {
		t.Error("after reopening: expected a file reference in place of just the chosen output")
	}
	c.rewind(find(t, events, calls("c1")))
	c.asks("Check again")
	if !bytes.Contains(b.last().Body, []byte(whole)) {
		t.Error("rewind didn't restore the full output")
	}
}

func TestPruneMoreThanOneBatch(t *testing.T) { both(t, testPruneMoreThanOneBatch) }

func testPruneMoreThanOneBatch(t *testing.T, over API) {
	var outputs fake.Reply
	var ids []string
	for i := range 101 {
		outputs = append(outputs, uses(`{"server":"oven","tool":"clean","arguments":{}}`))
		ids = append(ids, fmt.Sprintf(`"c%d"`, i+1))
	}
	batch := func(n int) fake.Part { return pruning(`{"calls":[` + strings.Join(ids[:n], ",") + `]}`) }
	b := newBakery(t, nil, outputs,
		fake.Reply{fake.Thinking("Finished cleaning"), pruning(`{}`)},
		fake.Reply{batch(101), batch(100), pruning(`{}`)},
		fake.Reply{pruning(`{"calls":["c1","c101"]}`), pruning(`{"calls":["c101"]}`), pruning(`{}`)},
		fake.Reply{fake.Text("Clean.")}, fake.Reply{fake.Text("Yes.")})
	b.over(over)
	whole := strings.Repeat("breadcrumbs ", 400)
	o := newOven(func(context.Context, string) (ToolResult, error) { return ToolResult{Text: whole}, nil })
	o.change("Bakery", cleanTool, PruneContextTool())
	c := b.create()
	c.Serve(o)
	c.asks("Clean all the trays")
	c.asks("All done?")
	events := c.closeAndCompare()
	if count(events, func(r CommandResult) bool { return r.Failed }) != 2 {
		t.Error("only the oversized and overlapping batches should fail")
	}
	for _, want := range []string{"100 of 101", "1 of 1", "\nc101 ", "No eligible outputs"} {
		if count(events, func(r CommandResult) bool { return strings.Contains(r.Text, want) }) != 1 {
			t.Errorf("missing prune list: %s", want)
		}
	}
	posts := b.posts()
	if len(posts) != 6 {
		t.Fatalf("got %d requests, want 6", len(posts))
	}
	remaining := []int{1, 0, 0}
	if over == APIMessages {
		remaining = []int{101, 101, 0}
		if count(events, func(s Shrunk) bool { return s.Why == ShrinkByModel && s.Outputs == 101 }) != 1 {
			t.Error("the queued batches should take effect together")
		}
	}
	for i, want := range remaining {
		if got := bytes.Count(posts[i+3].Body, []byte(whole)); got != want {
			t.Errorf("request %d has %d whole outputs, want %d", i+4, got, want)
		}
	}
}

func TestPruneRefusesInvalidSelections(t *testing.T) {
	b := newBakery(t, nil,
		fake.Reply{fake.Command{Command: `printf '%6000d' 1`}},
		fake.Reply{pruning(`{"calls":["c1","c500"]}`), pruning(`{"calls":["c1","c1"]}`), pruning(`{"text":"replace"}`), pruning(`{"calls":null}`)},
		fake.Reply{pruning(`{"calls":["c1"]}`), pruning(`{"calls":["c1"]}`)},
		fake.Reply{fake.Text("Done.")})
	c := b.create()
	o := newOven(nil)
	o.change("Bakery", PruneContextTool())
	c.Serve(o)
	c.asks("Test")
	events := c.closeAndCompare()
	if count(events, func(r CommandResult) bool { return r.Failed }) != 5 || count[Shrunk](events, nil) != 1 || !bytes.Contains(b.last().Body, []byte("$DESHI_CHAT/out/c1.txt")) {
		t.Error("invalid and repeated IDs must not change the selection")
	}
}

func TestPruneRequiresTheHostTool(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Command{Command: `printf '%6000d' 1`}}, fake.Reply{pruning(`{"calls":["c1"]}`)}, fake.Reply{fake.Text("Done.")})
	c := b.create()
	o := newOven(nil)
	o.change("Bakery", Tool{Name: "prune_context"})
	c.Serve(o)
	c.asks("Test")
	if len(o.called()) != 1 || count[Shrunk](c.closeAndCompare(), nil) != 0 {
		t.Error("a tool with the same name should be an ordinary server call")
	}
}

func TestPruneIsNotAppliedAfterARefusal(t *testing.T) {
	output := fake.Command{Command: `printf '%6000d' 1`}
	b := newBakery(t, nil, fake.Reply{output, output},
		fake.Reply{fake.Thinking("Check"), pruning(`{"calls":["c1"]}`), pruning(`{"calls":["c2"]}`)},
		fake.Reply{fake.Stop("refusal")})
	c := b.create()
	o := newOven(nil)
	o.change("Bakery", PruneContextTool())
	c.Serve(o)
	c.asks("Test")
	if count[Shrunk](c.closeAndCompare(), nil) != 0 || bytes.Count(b.last().Body, []byte("Queued.")) != 2 {
		t.Error("neither queued batch should survive an unsuccessful turn")
	}
}
