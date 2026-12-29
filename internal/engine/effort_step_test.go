package engine

import (
	"slices"
	"testing"

	"github.com/afrase/deshi/fake"
)

// The API's error can name more levels than the model takes. Each refusal
// narrows the choice, and the chat keeps the highest one that worked.
func TestEffortStepsDown(t *testing.T) {
	for _, over := range []API{APIResponses, APIChat} {
		t.Run(string(over), func(t *testing.T) {
			b := newBakery(t, nil, fake.Reply{fake.Text("Baked.")}, fake.Reply{fake.Text("Sold.")})
			b.over(over)
			b.silent(fake.Model{Efforts: []string{"high", "low"}})
			c := b.createSilent("ultra")
			c.asks("Bake")
			c.asks("Sell")
			if got := b.efforts(); got != "ultra|max|high|high" {
				t.Errorf("the requests had %s", got)
			}
			if got := c.Options().Effort; got != "high" {
				t.Errorf("the chat kept %q", got)
			}
			if got := refusedEfforts(c.closeAndCompare()); got != "ultra" {
				t.Errorf("the chat reported %q", got)
			}
			conn, err := b.connections.Get("work")
			b.must(err)
			l, err := b.connections.Listing(conn)
			b.must(err)
			if got := l.Found["loaf"][over].Refused; !slices.Equal(got, []string{"ultra", "max"}) {
				t.Errorf("the server refused %q", got)
			}
		})
	}
}

// Stop at the first accepted level. Never raise the effort, turn reasoning
// off with an explicit none, or try other values for an unknown field.
func TestLowerEfforts(t *testing.T) {
	for name, tc := range map[string]struct {
		pick  string
		takes []string
		want  string
	}{
		"next":            {"ultra", []string{"low", "max"}, "ultra|max"},
		"one left":        {"max", []string{"low"}, "max|low"},
		"no lower effort": {"low", []string{"none", "high"}, "low|-"},
		"unknown order":   {"odd", []string{"low", "high"}, "odd|-"},
		"no field":        {"ultra", nil, "ultra|-"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, fake.Reply{fake.Text("Baked.")})
			b.over(APIResponses)
			b.silent(fake.Model{Efforts: tc.takes})
			b.edit(func(c *Connection) { c.Models = map[string]Said{"loaf": {Efforts: []string{"low", "high", "max"}}} })
			c := b.createSilent(tc.pick)
			c.asks("Bake")
			if got := b.efforts(); got != tc.want {
				t.Errorf("the requests had %s, want %s", got, tc.want)
			}
		})
	}
}

// Without a list in the refusal use the efforts that were offered when the
// user picked. Even if none work, the chat reports the user's choice once.
func TestEffortStepsDownToDefault(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Text("Baked.")})
	b.over(APIMessages)
	b.silent(fake.Model{Adaptive: true})
	b.edit(func(c *Connection) {
		c.Models = map[string]Said{"loaf": {Efforts: []string{"high", "low", "medium", "max"}}}
	})
	c := b.createSilent("high")
	c.asks("Bake")
	if got := b.efforts(); got != "high|medium|low|-" {
		t.Errorf("the requests had %s", got)
	}
	if got := b.loaf().Efforts; !slices.Equal(got, []string{"max"}) {
		t.Errorf("the model still lists %q", got)
	}
	if got := refusedEfforts(c.closeAndCompare()); got != "high" {
		t.Errorf("the chat reported %q", got)
	}
}
