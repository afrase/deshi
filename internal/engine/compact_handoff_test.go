package engine

import (
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
)

func TestIncompleteSummary(t *testing.T) {
	for _, stop := range []fake.Stop{fake.Length, fake.Window} {
		t.Run(string(stop), func(t *testing.T) {
			partial := fake.Reply{fake.Text("The missing half"), stop}
			b := newBakery(t, nil, fake.Reply{fake.Text("Done.")}, partial, partial, fake.Reply{fake.Text("Here.")})
			c := b.create()
			c.say("Bake rye")
			c.ends(1)
			c.compact("", false)
			c.ends(2)
			events := c.closeAndCompare()
			if n := count(events, func(v RequestVoid) bool { return v.Error.Kind == KindNoSummary && v.Usage != nil }); n != 2 {
				t.Fatalf("got %d incomplete attempts, want 2", n)
			}
			if got := compactions(events); len(got) != 1 || got[0].How != "plain" || strings.Contains(got[0].Text, "The missing half") {
				t.Fatalf("got %+v", got)
			}
			s, err := b.Open(t.Context(), c.Info().ID)
			b.must(err)
			again := b.watch(s)
			again.say("And now?")
			again.ends(3)
			if body := string(b.last().Body); strings.Contains(body, "The missing half") || !strings.Contains(body, "Bake rye") {
				t.Errorf("after reopening: %s", body)
			}
			again.closeAndCompare()
		})
	}
}
