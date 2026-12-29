package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/notes"
	"github.com/afrase/deshi/internal/view"
)

const ovenLines = "oven: The oven of the shop.\n- bake(loaves: integer, flour?): Bakes loaves. Never at night.\n- clean(): Cleans the oven."

// noted is the note on the servers with these lines, as the model gets it.
func noted(lines string) string {
	return `<note kind="servers">` + serversText + "\n" + lines + "</note>"
}

func TestServersNote(t *testing.T) {
	oven := offer{name: "oven", about: "The oven of the shop", tools: []Tool{bakeTool, cleanTool}, listed: true}
	cold := offer{name: "oven", about: "The oven is cold", tools: []Tool{cleanTool}, listed: true}
	mute := offer{name: "mill"}
	knows := func(offers ...offer) map[string]log.Server {
		known := map[string]log.Server{}
		for _, o := range offers {
			known[o.name] = o.told()
		}
		return known
	}
	for name, c := range map[string]struct {
		known  map[string]log.Server
		offers []offer
		note   string
		told   string
	}{
		"nobody has asked":   {knows(oven), nil, "", ""},
		"there are none":     {nil, []offer{}, "", ""},
		"new ones":           {nil, []offer{mute, oven}, noted("mill: not connected yet: call mcp with this server to see its tools\n" + ovenLines), "mill oven"},
		"nothing is new":     {knows(oven, mute), []offer{mute, oven}, "", ""},
		"one has changed":    {knows(oven, mute), []offer{mute, cold}, noted("oven: The oven is cold.\n- clean(): Cleans the oven."), "oven"},
		"one gives none now": {knows(oven), []offer{{name: "oven"}}, "", ""},
		"one gives them now": {knows(mute), []offer{{name: "mill", listed: true}}, noted("mill: It has no tools."), "mill"},
		"one is gone":        {knows(oven, mute), []offer{mute}, `<note kind="servers">oven: no longer available</note>`, "-oven"},
		"one for another":    {knows(mute), []offer{oven}, noted("mill: no longer available\n" + ovenLines), "-mill oven"},
	} {
		note, told := serversNote(c.known, c.offers, maxNote)
		if note != c.note {
			t.Errorf("%s: got\n%s\nwant\n%s", name, note, c.note)
		}
		var names []string
		known := notes.KnownOn(view.With(nil, log.Session{}, log.Input{Told: &log.Told{Servers: toldOf(c.known)}}, log.Input{Told: &log.Told{Servers: told}})).Servers
		for server, state := range told {
			if state == nil {
				server = "-" + server
			}
			names = append(names, server)
		}
		slices.Sort(names)
		if got := strings.Join(names, " "); got != c.told {
			t.Errorf("%s: told is %q, not %q", name, got, c.told)
		}
		if again, _ := serversNote(known, c.offers, maxNote); again != "" {
			t.Errorf("%s: told again is %s", name, again)
		}
	}
}

func toldOf(known map[string]log.Server) map[string]*log.Server {
	told := map[string]*log.Server{}
	for name, server := range known {
		told[name] = &server
	}
	return told
}

// big is a server whose lines take about so many bytes, with ten tools.
func big(name string, size int) offer {
	o := offer{name: name, about: "It is big", listed: true}
	for i := range 10 {
		o.tools = append(o.tools, Tool{Name: fmt.Sprintf("tool%d", i), Description: strings.Repeat("x", size/10-13)})
	}
	return o
}

// The note stays within its size: a server that is too big has only names, and
// if all together are, the biggest go first.
func TestServerDisclosure(t *testing.T) {
	o := big("oven", 700)
	for limit, want := range map[int]string{maxNote: "signatures", 500: "names", 110: "partial"} {
		_, told := serversNote(nil, []offer{o}, limit)
		if got := told[o.name].Display; got != want {
			t.Errorf("at %d got %s, want %s", limit, got, want)
		}
	}
}

func TestTheSizeOfTheServersNote(t *testing.T) {
	long := offer{name: "long", listed: true}
	for i := range 900 {
		long.tools = append(long.tools, Tool{Name: fmt.Sprintf("tool%03d", i)})
	}
	var many []offer
	for i := range 30 {
		o := long
		o.name = fmt.Sprintf("s%02d", i)
		o.about = strings.Repeat("rye and ", 100)
		many = append(many, o)
	}
	for name, c := range map[string]struct {
		offers []offer
		limit  int
		want   string // the start of each server's text
	}{
		"up to 10 KB":      {[]offer{big("a", 10000), big("b", 5000)}, maxNote, "a: It is big. - tool0()|b: It is big. - tool0()"},
		"over that":        {[]offer{big("a", 10400), big("b", 200)}, maxNote, "a: It is big. tool0, tool1, tool2, |b: It is big. - tool0()"},
		"all together":     {[]offer{big("a", 6000), big("b", 7000), big("c", 5000)}, maxNote, "a: It is big. - tool0()|b: It is big. tool0, tool1, tool2, |c: It is big. - tool0()"},
		"a small window":   {[]offer{big("a", 600), big("b", 500)}, 750, "a: It is big. tool0, tool1, tool2, |b: It is big. tool0, tool1, tool2, "},
		"a tiny part each": {[]offer{big("a", 600), big("b", 500)}, 230, "a: It is big. 10 tools|b: It is big. 10 tools"},
		"many names":       {[]offer{long}, maxNote, "long: tool000, tool001, "},
		"too many names":   {many, maxNote, strings.TrimSuffix(strings.Repeat("s: rye and rye |", 30), "|")},
	} {
		note, _ := serversNote(nil, c.offers, c.limit)
		if most := c.limit + len(`<note kind="servers"></note>`); len(note) > most {
			t.Errorf("%s: it has %d bytes", name, len(note))
		}
		var got []string
		for _, line := range strings.Split(strings.TrimSuffix(note, "</note>"), "\n")[1:] {
			if strings.HasPrefix(line, "- ") {
				if last := got[len(got)-1]; !strings.Contains(last, " - ") {
					got[len(got)-1] += " " + strings.TrimRight(line, ": x")
				}
				continue
			}
			got = append(got, line)
		}
		want := strings.Split(c.want, "|")
		if len(got) != len(want) {
			t.Errorf("%s: got %q", name, got)
			continue
		}
		for i := range want {
			if name == "too many names" {
				got[i] = "s" + got[i][3:]
				if !strings.Contains(got[i], "... tool000, ") || !strings.HasSuffix(got[i], " more") {
					t.Errorf("%s: a server has %s", name, got[i])
				}
			}
			if !strings.HasPrefix(got[i], want[i]) {
				t.Errorf("%s: got %s\nwant %s", name, got[i], want[i])
			}
		}
	}
	if got := long.names(maxNames); len(got) > maxNames || len(got) < maxNames-20 || !strings.HasSuffix(got, ", tool164 and 735 more") {
		t.Errorf("%d bytes of names are %s", len(got), got)
	}
}

// serverNotes gives the servers notes of a chat, "" for a message without one.
func (c *chat) serverNotes() []string {
	var notes []string
	for _, e := range c.history() {
		if in, ok := e.Body.(Input); ok {
			if len(in.Notes) > 0 && strings.HasPrefix(in.Notes[0], `<note kind="servers">`) {
				notes = append(notes, in.Notes[0])
			} else {
				notes = append(notes, "")
			}
		}
	}
	return notes
}

// Servers that come, change and go are told with the next message, and nothing
// that was sent before changes for it.
func TestServersChangeInAChat(t *testing.T) {
	yes := fake.Reply{fake.Thinking("Hm"), fake.Text("Yes.")}
	b := newBakery(t, nil, slices.Repeat([]fake.Step{yes}, 12)...)
	c := b.create()
	oven, mill := newOven(nil), &oven{name: "mill"}
	c.asks("One")
	c.Serve(oven)
	c.asks("Two")
	c.asks("Three")
	oven.change("Hot", cleanTool)
	c.Serve(oven, mill)
	c.asks("Four")
	c.asks("Five")
	c.Serve(mill)
	c.asks("Six")
	hot := noted("mill: It has no tools.\noven: Hot.\n- clean(): Cleans the oven.")
	want := []string{"", noted(ovenLines), "", hot, "", `<note kind="servers">oven: no longer available</note>`}
	if got := c.serverNotes(); !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n\n"), strings.Join(want, "\n\n"))
	}
	b.checkPrefixes()

	// A rewind takes the last word on them away with it.
	c.rewind(find(t, c.history(), says("Four")))
	c.asks("Four again")
	if got, now := c.serverNotes(), noted("mill: It has no tools.\noven: no longer available"); got[3] != now {
		t.Errorf("after a rewind it was told %q", got[3])
	}
	// Another model, and a fork that has none.
	b.must(c.SetOptions(t.Context(), Options{Connection: "work", Model: "gardener-1"}))
	c.asks("Five again")
	fork := c.fork(0, "")
	fork.asks("And here?")
	if got := fork.serverNotes(); got[4] != "" || got[5] != `<note kind="servers">mill: no longer available</note>` {
		t.Errorf("the fork was told %q", got)
	}
	// Who reads the chat again knows what it was told.
	b.must(c.Close(t.Context()))
	s, err := b.Open(t.Context(), c.id)
	b.must(err)
	c = b.watch(s)
	c.Serve(mill)
	c.asks("Six again")
	if got := c.serverNotes(); got[5] != "" {
		t.Errorf("it was told again: %q", got[5])
	}
}

// Of a chat that is made shorter the model forgets the servers, so it is told
// all there is, once, and not what was said in the turn that goes on.
func TestServersAfterACompaction(t *testing.T) {
	for _, plain := range []bool{false, true} {
		t.Run(fmt.Sprintf("plain=%v", plain), func(t *testing.T) {
			b := newBakery(t, nil, fake.Reply{fake.Text("Yes.")})
			c := b.create()
			oven := newOven(nil)
			c.Serve(oven)
			c.asks("Bake")
			oven.change("Hot", cleanTool)
			if !plain {
				b.server.Add(fake.Reply{fake.Text("So far.")})
			}
			c.compact("", plain)
			c.ends(2)
			b.server.Add(fake.Reply{fake.Text("Yes.")})
			c.asks("And now?")
			last := string(b.last().Body)
			if n := strings.Count(last, `kind=\"servers\"`); n != 1 || !strings.Contains(last, "oven: Hot.") {
				t.Errorf("the model gets %d notes in %s", n, last)
			}
		})
	}
}

func TestACompactionInATurnTellsTheServersOnce(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Text("Yes.")}, fake.HTTPError{Status: 413, Body: "too large"}, fake.HTTPError{Status: 413, Body: "too large"}, fake.Reply{fake.Text("Yes.")})
	c := b.create()
	oven := newOven(nil)
	c.Serve(oven)
	c.asks("Bake")
	oven.change("Hot", cleanTool)
	c.asks("Clean")
	last := string(b.last().Body)
	if n := strings.Count(last, `kind=\"servers\"`); n != 1 || !strings.Contains(last, "oven: Hot.") || !strings.Contains(last, `kind=\"summary\"`) {
		t.Errorf("the model gets %d notes in %s", n, last)
	}
}

// If the note on the servers has no room beside what else is to be told, it
// comes with the next message.
func TestServersThatDoNotFit(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Text("Yes.")})
	b.tellSize(8000)
	bodies := []log.Body{log.Turn{Turn: 1}, log.Input{Text: "Serve"}}
	for i := range 8 {
		call := fmt.Sprintf("c%d", i+1)
		bodies = append(
			bodies, log.Reply{Stop: log.StopToolUse, Calls: []log.Call{{Call: call, Command: "serve"}}},
			log.Command{Call: call, Command: "serve " + strings.Repeat("rye ", 20)}, log.Result{Call: call, How: log.HowRunning},
		)
	}
	bodies = append(bodies, log.Reply{Stop: log.StopEnd, Text: "They run."}, log.End{Turn: 1, How: log.EndDone})
	for i := range 8 {
		bodies = append(bodies, log.Ended{Call: fmt.Sprintf("c%d", i+1), How: log.HowEnded})
	}
	c := b.written(bodies...)
	c.Serve(newOven(nil))
	c.compact("", true)
	c.ends(2)
	c.asks("And now?")
	if got := c.serverNotes(); !strings.Contains(got[len(got)-1], "oven: ") {
		t.Errorf("it was told %q", got)
	}
}

// A message in a turn brings the news too, and so does Continue.
func TestServersAreToldInATurn(t *testing.T) {
	hold := make(chan struct{})
	b := newBakery(t, nil, fake.Reply{fake.Text("I look."), fake.Silence(hold)}, fake.Reply{fake.Text("Yes.")}, fake.HTTPError{Status: 402, Body: "pay"}, fake.Reply{fake.Text("Yes.")})
	c := b.create()
	c.say("Bake")
	c.wait("text", func(events []Event) bool { return count[Text](events, nil) > 0 })
	oven := newOven(nil)
	c.Serve(oven)
	answer := make(chan bool)
	go func() {
		taken, err := c.Steer(t.Context(), Prompt{Text: "Use rye."})
		answer <- taken && err == nil
	}()
	for waits := 0; waits == 0; {
		c.do(func() { waits = len(c.turn.steers) })
	}
	close(hold)
	if !<-answer {
		t.Error("the message was not taken")
	}
	c.ends(1)
	c.say("Again")
	c.ends(2)
	c.Serve()
	b.must(c.Continue(t.Context()))
	c.ends(3)
	want := []string{"", noted(ovenLines), "", `<note kind="servers">oven: no longer available</note>`}
	if got := c.serverNotes(); !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
	b.checkPrefixes()
}

// A host that takes its time to say what it has holds up the message and
// nothing else.
func TestASlowHost(t *testing.T) {
	hold := make(chan struct{})
	b := newBakery(t, nil, fake.Reply{fake.Text("I look."), fake.Silence(hold)}, fake.Reply{fake.Text("Yes.")})
	c := b.create()
	c.say("Bake")
	c.wait("request", func(events []Event) bool { return count[RequestStarted](events, nil) > 0 })
	mute := &muteServer{asked: make(chan struct{}, 1)}
	c.Serve(mute)
	ctx, cancel := context.WithCancel(t.Context())
	answer := make(chan error)
	go func() {
		_, err := c.Steer(ctx, Prompt{Text: "Use rye."})
		answer <- err
	}()
	<-mute.asked
	b.must(c.Stop(t.Context()))
	c.ends(1)
	cancel()
	if err := <-answer; !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	close(hold)
	// One that fails, or panics, is told as one that nobody has reached.
	c.Serve(&oven{name: "shed", err: errors.New("locked")}, panics{})
	c.asks("And now?")
	want := noted("panics: not connected yet: call mcp with this server to see its tools\nshed: not connected yet: call mcp with this server to see its tools")
	if got := c.serverNotes(); got[len(got)-1] != want {
		t.Errorf("got %q", got)
	}
}

// Nor does it hold up who speaks to a chat that is closed meanwhile.
func TestASlowHostOfAClosedChat(t *testing.T) {
	for name, speak := range map[string]func(*chat) error{
		"Send":     func(c *chat) error { return c.Send(t.Context(), Prompt{Text: "Bake"}) },
		"Steer":    func(c *chat) error { _, err := c.Steer(t.Context(), Prompt{Text: "Bake"}); return err },
		"Continue": func(c *chat) error { return c.Continue(t.Context()) },
		"Compact":  func(c *chat) error { return c.Compact(t.Context(), "", true) },
	} {
		c := newBakery(t, nil).create()
		mute := &muteServer{asked: make(chan struct{}, 1)}
		c.Serve(mute)
		answer := make(chan error, 1)
		go func() { answer <- speak(c) }()
		<-mute.asked
		c.b.must(c.Close(t.Context()))
		select {
		case err := <-answer:
			if !errors.Is(err, ErrClosed) {
				t.Errorf("%s: got %v", name, err)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("%s hangs", name)
		}
	}
}

type panics struct{}

func (panics) Name() string { return "panics" }

func (panics) Tools(context.Context) (about string, tools []Tool, err error) { panic("crumbs") }

func (panics) Call(context.Context, string, json.RawMessage) (ToolResult, error) { panic("crumbs") }

// A list in another order is no other list.
func TestTheOrderOfToolsIsNoNews(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Text("Yes.")}, fake.Reply{fake.Text("Yes.")})
	c := b.create()
	server := newOven(nil)
	c.Serve(server)
	c.asks("One")
	server.change(server.about, bakeTool, cleanTool)
	c.asks("Two")
	if got := c.serverNotes(); !reflect.DeepEqual(got, []string{noted(ovenLines), ""}) {
		t.Errorf("got %q", got)
	}
}
