package deshi

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
)

// A reader that takes its time holds nobody up. It misses pieces, and no
// logged event.
func TestASlowReader(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Text(strings.Repeat("rye bread ", maxPassing))}, fake.Reply{fake.Text("Yes.")})
	c := b.create()
	c.say("Bake")
	var logged []Event
	pieces := 0
	for e, err := range c.Events(t.Context(), 3) {
		b.must(err)
		if e.N == 0 {
			pieces++
			continue
		}
		logged = append(logged, e)
		if e.N == 3 { // the turn has begun, and goes on without this reader
			c.ends(1)
			c.say("And again")
			c.ends(2)
		}
		if end, ok := e.Body.(TurnEnded); ok && end.Turn == 2 {
			break
		}
	}
	if pieces > maxPassing {
		t.Errorf("%d pieces were kept", pieces)
	}
	if all := c.closeAndCompare(); !reflect.DeepEqual(logged, all[2:]) {
		t.Errorf("it got\n%s\nof\n%s", script(logged), script(all))
	}
}

func TestEventsEnd(t *testing.T) {
	b := newBakery(t, nil)
	c := b.create()
	ctx, cancel := context.WithCancel(t.Context())
	n := 0
	for e, err := range c.Events(ctx, 0) {
		if err != nil {
			if !errors.Is(err, context.Canceled) || n != 2 {
				t.Errorf("after %d events: %v", n, err)
			}
			break
		}
		n++
		if _, ok := e.Body.(OptionsChanged); ok {
			cancel()
		}
	}
	cancel()
	b.must(c.Close(t.Context()))
	for name, events := range map[string]func(func(Event, error) bool){"events": c.Events(t.Context(), 0), "history": c.History(t.Context())} {
		for _, err := range events {
			if !errors.Is(err, ErrClosed) {
				t.Errorf("the %s of a closed chat: %v", name, err)
			}
		}
	}
}

// Another address is another server: it gets no JSON of the first one.
func TestAConnectionMoves(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Thinking("Hm"), fake.Text("Yes.")}, fake.Reply{fake.Text("Here.")})
	c := b.create()
	c.say("Bake")
	c.ends(1)
	connections, err := b.Connections()
	b.must(err)
	connections[0].BaseURL += "/proxy"
	b.must(b.SaveConnection(connections[0]))
	if _, err := b.Refresh(t.Context(), "work"); err != nil {
		t.Fatal(err)
	}
	c.say("Are you there?")
	c.ends(2)
	last := b.posts()[1]
	if last.Path != "/proxy/v1/messages" || strings.Contains(string(last.Body), "signature") {
		t.Errorf("%s got %s", last.Path, last.Body)
	}
	if got := script(c.closeAndCompare()); !strings.Contains(got, "end done\noptions\nturn") {
		t.Errorf("got\n%s", got)
	}
}
