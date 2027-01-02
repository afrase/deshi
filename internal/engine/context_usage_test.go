package engine

import (
	"bytes"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

func TestContextLevel(t *testing.T) {
	for _, tc := range []struct {
		tokens, limit int64
		want          int
	}{
		{100, 0, 0}, {699, 1000, 0}, {700, 1000, 70}, {849, 1000, 70},
		{850, 1000, 85}, {949, 1000, 85}, {950, 1000, 95},
	} {
		if got := contextLevel(tc.tokens, tc.limit); got != tc.want {
			t.Errorf("%d of %d: level %d, want %d", tc.tokens, tc.limit, got, tc.want)
		}
	}
}

func TestContextWarningPath(t *testing.T) {
	in := log.Input{Notes: []string{"estimate"}, Told: &log.Told{ContextPercent: 85}}
	if len(withoutLists(in)) != 0 {
		t.Error("a summary would repeat an obsolete estimate")
	}
	rs := view.With(nil, in)
	for _, after := range []log.Body{log.Compact{}, log.Shrink{}, log.Rewind{To: 0}} {
		if lastContextLevel(view.With(rs, after)) != 0 {
			t.Errorf("warning still active after %T", after)
		}
	}
}

func TestContextWarnings(t *testing.T) { both(t, testContextWarnings) }

func testContextWarnings(t *testing.T, over API) {
	b := newBakery(t, nil,
		fake.Reply{fake.Thinking("Check"), fake.Text(strings.Repeat("rye ", 22_000)), fake.Command{Command: "echo bread"}},
		fake.Reply{fake.Text("Done.")}, yes, yes, yes, yes)
	b.over(over)
	b.tellSize(40_000)
	c := b.create()
	o := newOven(nil)
	o.change("Bakery", PruneContextTool())
	c.Serve(o)
	c.asks("Bake")
	check := func(index, want int) {
		t.Helper()
		posts := b.posts()
		if len(posts) <= index {
			t.Fatalf("only %d requests", len(posts))
		}
		if got := bytes.Count(posts[index].Body, []byte("of 40000 context tokens used. Automatic compaction starts above 30000")); got != want {
			t.Errorf("request %d: %d warnings, want %d", index, got, want)
		}
	}
	check(0, 0)
	check(1, 1)
	c.closeAndCompare()
	s, err := b.Open(t.Context(), c.id)
	b.must(err)
	c = b.watch(s)
	c.Serve(o)
	c.asks("More?")
	check(2, 1)
	o.change("Bakery", cleanTool)
	c.asks(strings.Repeat("oat ", 3_800))
	check(3, 1)
	o.change("Bakery", Tool{Name: "prune_context"})
	c.asks("Done?")
	check(4, 1)
	o.change("Bakery", PruneContextTool())
	c.asks("Ready?")
	check(5, 2)
	if !bytes.Contains(b.last().Body, []byte("Consider using prune_context")) {
		t.Error("no pruning suggestion")
	}
	c.closeAndCompare()
}
