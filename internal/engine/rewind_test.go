package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/notes"
	"github.com/afrase/deshi/internal/view"
)

func (c *chat) rewind(at int64) Prompt {
	c.b.t.Helper()
	p, err := c.Rewind(c.b.t.Context(), at)
	c.b.must(err)
	return p
}

// history gives the chat as it stands.
func (c *chat) history() []Event {
	c.b.t.Helper()
	var events []Event
	for e, err := range c.History(c.b.t.Context()) {
		c.b.must(err)
		events = append(events, e)
	}
	return events
}

// find gives the number of the last event with a body of the type T that fits.
func find[T Body](t *testing.T, events []Event, fits func(T) bool) int64 {
	t.Helper()
	for _, e := range slices.Backward(events) {
		if b, ok := e.Body.(T); ok && fits(b) {
			return e.N
		}
	}
	t.Fatalf("no such event among\n%s", script(events))
	return 0
}

func says(text string) func(Input) bool { return func(in Input) bool { return in.Text == text } }

func calls(call string) func(CommandStarted) bool {
	return func(c CommandStarted) bool { return c.Call == call }
}

func TestPointOf(t *testing.T) {
	two := log.Reply{Request: 7, Calls: []log.Call{{Call: "c1"}, {Call: "c2"}}}
	bodies := []log.Body{
		log.Session{}, log.Options{}, log.Turn{}, log.Input{Text: "Bake"}, log.Request{}, log.Void{Request: 5}, // 1 to 6
		log.Request{}, two, log.Command{Call: "c1"}, log.Result{Call: "c1", How: log.HowRunning}, log.Result{Call: "c2"}, // 7 to 11
		log.Input{Text: "Rye!", Steered: true}, log.Request{}, log.Shrink{}, log.Reply{Request: 13}, log.End{}, // 12 to 16
		log.Turn{}, log.Request{For: log.ForCompact}, log.Compact{Request: 18}, log.End{}, // 17 to 20
		log.Turn{}, log.Input{Text: "Eat"}, log.Request{}, log.Reply{Request: 23, Text: "Eaten"}, log.Ended{Call: "c1"}, log.End{}, // 21 to 26
		log.Rewind{To: 24}, log.Turn{}, log.Request{}, log.Reply{Request: 29, Calls: []log.Call{{Call: "c3"}}}, log.Command{Call: "c3"}, // 27 to 31
	}
	var records []log.Record
	for _, b := range bodies {
		records = append(records, log.Record{N: int64(len(records) + 1), Body: b})
	}
	want := map[int64]point{
		4: {to: 2, input: log.Input{Text: "Bake"}},
		7: {to: 11}, 8: {to: 11}, 9: {to: 11}, 10: {to: 11}, 11: {to: 11},
		12: {to: 11, input: log.Input{Text: "Rye!", Steered: true}},
		13: {to: 15}, 15: {to: 15},
		22: {to: 20, input: log.Input{Text: "Eat"}},
		23: {to: 24}, 24: {to: 24},
		25: {to: 11}, // the end of c1 is shown, though it was cut
		27: {to: 26, undo: true},
	}
	for at := int64(-1); at < 40; at++ {
		got, err := pointOf(records, at)
		if w, ok := want[at]; !reflect.DeepEqual(got, w) || ok != (err == nil) || !ok && !errors.Is(err, ErrPoint) {
			t.Errorf("at %d: got %+v, %v", at, got, err)
		}
	}
	// What the second rewind cuts is no point any more, also if its server is
	// shown because it runs.
	records = append(records, log.Record{N: 32, Body: log.Rewind{To: 2}})
	for at := int64(1); at < 32; at++ {
		if got, err := pointOf(records, at); err == nil {
			t.Errorf("at %d, which was cut: got %+v", at, got)
		}
	}
	if got, err := pointOf(records, 32); err != nil || got.to != 31 || !got.undo {
		t.Errorf("the undo: got %+v, %v", got, err)
	}
}

// From every point of a chat with a halving and two compactions the next
// request is that of a chat that never went further. Each time all of it comes
// back.
func TestRewindToEveryPoint(t *testing.T) {
	b := newBakery(
		t, nil,
		fake.Reply{fake.Thinking("Hm"), fake.Text("I'll look."), fake.Command{Command: "echo rye"}, fake.Command{Command: "exit 1"}},
		fake.Reply{fake.Thinking("So"), fake.Text("Rye.")},
		fake.HTTPError{Status: 413, Body: "too large"}, fake.Reply{fake.Thinking("Oh"), fake.Command{Command: "echo oat"}}, fake.Reply{fake.Text("Oat.")},
		fake.Reply{fake.Thinking("Short"), fake.Text("The user asks for flour.")},
		fake.Reply{fake.Thinking("Now"), fake.Command{Command: "echo bun"}},
		fake.Reply{fake.Text("One"), fake.Command{Command: "echo never"}, fake.Window}, fake.Reply{fake.Text("The user wants buns.")},
		fake.Reply{fake.Thinking("Last"), fake.Text("Buns.")},
		fake.Reply{fake.Thinking("Yes"), fake.Text("Here.")},
	)
	b.must(os.WriteFile(filepath.Join(b.folder, "AGENTS.md"), []byte("Use rye."), 0o600))
	c := b.create()
	b.must(c.Send(t.Context(), Prompt{Text: "Which flour?", Images: []Image{{Type: "image/png", Data: []byte("a loaf")}}}))
	c.ends(1)
	c.say("And here?")
	c.ends(2)
	c.compact("", false)
	c.ends(3)
	c.say("Bake buns")
	c.ends(4)
	whole := c.history()
	if s, k := count[Shrunk](whole, nil), count[Compacted](whole, nil); s != 1 || k != 2 {
		t.Fatalf("%d halvings and %d compactions in\n%s", s, k, script(whole))
	}
	turn := 5
	const last = "Are you there?"
	c.say(last)
	c.ends(turn)
	posts := b.posts()
	want := blocks(t, posts[len(posts)-1])
	c.rewind(find(t, c.history(), says(last)))

	points := 0
	for _, e := range whole {
		_, err := c.Rewind(t.Context(), e.N)
		if errors.Is(err, ErrPoint) {
			continue
		}
		b.must(err)
		points++
		c.noTurnIsOpen()
		records := readLog(t, c.dir)
		rewound := records[len(records)-1]
		to := records[:rewound.Body.(log.Rewind).To]
		n := notes.Due(records, false)
		in := log.Input{Notes: n.Notes, Text: "Go"}
		if _, given := givenFiles(to); !given {
			in.Files = []log.File{{Path: filepath.Join(linkless(t, b.folder), "AGENTS.md"), Text: "Use rye."}}
		}
		request, _, err := c.request(to, Connection{}, records[1].Body.(log.Options), false, in)
		b.must(err)
		body, err := adapterTo(b.server, "messages").Build(request)
		b.must(err)
		b.server.Add(fake.Reply{fake.Thinking("Yes"), fake.Text("Gone.")}, fake.Reply{fake.Thinking("Yes"), fake.Text("Here.")})
		c.say("Go")
		turn++
		c.ends(turn)
		posts := b.posts()
		if got, want := blocks(t, posts[len(posts)-1]), blocks(t, fake.Request{Body: body}); !slices.Equal(got, want) {
			t.Errorf("after a rewind to %d the model got\n%q\nwant\n%q", e.N, got, want)
		}

		c.rewind(rewound.N)
		if got := c.history(); !reflect.DeepEqual(got[:len(whole)], whole) {
			t.Fatalf("after the undo of a rewind to %d the chat is\n%s", e.N, script(got))
		}
		c.say(last)
		turn++
		c.ends(turn)
		posts = b.posts()
		if got := blocks(t, posts[len(posts)-1]); !slices.Equal(got, want) {
			t.Errorf("after the undo of a rewind to %d the model got\n%q\nwant\n%q", e.N, got, want)
		}
		c.rewind(find(t, c.history(), says(last)))
	}
	if points < 20 {
		t.Errorf("only %d points", points)
	}
	c.sameWhenReadBack()
}

// sameWhenReadBack closes the chat and checks that all its events, and those
// that count, are the same when it is opened again.
func (c *chat) sameWhenReadBack() {
	t := c.b.t
	t.Helper()
	stood := c.history()
	c.b.must(c.Close(t.Context()))
	<-c.done
	logged := func(events []Event) []Event {
		return slices.DeleteFunc(slices.Clone(events), func(e Event) bool { return e.N == 0 })
	}
	live := logged(c.events())
	s, err := c.b.Open(t.Context(), c.id)
	c.b.must(err)
	again := c.b.watch(s)
	again.wait("last event", func(events []Event) bool { return len(events) >= len(live) })
	if got := again.events(); !reflect.DeepEqual(got, live) {
		t.Errorf("read back\n%s\nlive\n%s", script(got), script(live))
	}
	// Close may have ended a command.
	if got := again.history(); len(got) < len(stood) || !reflect.DeepEqual(got[:len(stood)], stood) {
		t.Errorf("then the chat is\n%s\nand was\n%s", script(got), script(stood))
	}
	c.b.must(again.Close(t.Context()))
}

// A message that was stopped at once and edited: the model never hears of the
// first version.
func TestRewindAfterStop(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Text("Hello.")}, fake.Reply{fake.Thinking("Hm"), fake.Silence(nil)}, fake.Reply{fake.Text("Rye it is.")})
	c := b.create()
	c.say("Hi")
	c.ends(1)
	first := Prompt{ID: "p7", Text: "Use wheat", Images: []Image{{Type: "image/png", Data: []byte("wheat")}}}
	sent := first
	sent.Notes = []Note{{Kind: "weather", Text: "Rain"}}
	b.must(c.Send(t.Context(), sent))
	c.wait("thinking", func(events []Event) bool { return count[Thinking](events, nil) > 0 })
	if _, err := c.Rewind(t.Context(), find(t, c.events(), says("Use wheat"))); !errors.Is(err, ErrRunning) {
		t.Errorf("in a turn: %v", err)
	}
	c.stops()
	if got := c.rewind(find(t, c.history(), says("Use wheat"))); !reflect.DeepEqual(got, first) {
		t.Errorf("back came %+v", got)
	}
	c.noTurnIsOpen()
	c.say("Use rye")
	c.ends(3)
	posts := b.posts()
	if got := blocks(t, posts[len(posts)-1]); len(got) != 4 || !strings.Contains(got[3], "Use rye") {
		t.Errorf("the model got %q", got)
	}
	want := "end done\nrewind\nturn\ninput Use rye\nrequest\nreply end Rye it is.\nend done"
	if got := script(c.history()); !strings.HasSuffix(got, want) || strings.Contains(got, "wheat") {
		t.Errorf("the chat is\n%s", got)
	}
	c.sameWhenReadBack()
}

// noTurnIsOpen looks for a turn that a screen would take for running.
func (c *chat) noTurnIsOpen() {
	c.b.t.Helper()
	open := false
	for _, e := range c.history() {
		switch e.Body.(type) {
		case TurnStarted:
			open = true
		case TurnEnded, Rewound:
			open = false
		default:
		}
	}
	if open {
		c.b.t.Errorf("a turn is open in\n%s", script(c.history()))
	}
}

// A server that was started in the part that is gone lives on. It is named to
// the model once, and so is its end. A screen has its row all the time.
func TestAServerOutlivesARewind(t *testing.T) {
	b := newBakery(
		t, nil, fake.Reply{fake.Text("Hello.")},
		fake.Reply{fake.Command{Command: server, Wait: 1}}, fake.Reply{fake.Text("It runs.")},
		fake.Reply{fake.Text("I see it.")}, fake.Reply{fake.Text("Yes.")}, fake.Reply{fake.Text("It ended.")}, fake.Reply{fake.Text("I know.")},
	)
	c := b.create()
	c.say("Hi")
	c.ends(1)
	c.say("Serve")
	c.ends(2)
	c.rewind(find(t, c.history(), says("Serve")))
	if running := c.Running(); len(running) != 1 || running[0].Call != "c1" {
		t.Errorf("running is %+v", running)
	}
	if got := script(c.history()); !strings.HasSuffix(got, "end done\nrewind\ncommand\nresult c1 running ready\n"+strings.SplitAfterN(got, "ready\n", 2)[1]) {
		t.Errorf("the chat is\n%s", got)
	}
	if _, err := c.Rewind(t.Context(), find(t, c.history(), calls("c1"))); !errors.Is(err, ErrPoint) {
		t.Errorf("back to a command that was cut: %v", err)
	}
	c.say("What runs?")
	c.ends(3)
	c.say("Still?")
	c.ends(4)
	b.touch("stop")
	c.ends(5) // the harness's own
	c.say("And now?")
	c.ends(6)

	events := c.history()
	got := told(events)
	for note, times := range map[string]int{`input <job id="c1" status="running"`: 1, "<left_out>": 1, `input <job id="c1" status="failed"`: 1, "\nended c1": 1, "\ncommand": 1} {
		if n := strings.Count(got, note); n != times {
			t.Errorf("%s is there %d times in\n%s", note, n, got)
		}
	}
	if !strings.Contains(got, `input <job id="c1" status="running" pid="N" stop="kill -- -N">`) {
		t.Errorf("the chat is\n%s", got)
	}
	// Its end was only told in this part, so it is told again.
	c.rewind(find(t, events, says("Still?")))
	b.server.Add(fake.Reply{fake.Text("Yes.")})
	c.say("Is it there?")
	c.ends(7)
	posts := b.posts()
	if last := string(posts[len(posts)-1].Body); strings.Count(last, `status=\"failed\"`) != 1 || strings.Count(last, `status=\"running\"`) != 1 {
		t.Errorf("the model got %s", last)
	}
	c.sameWhenReadBack()
}

// After a rewind nothing starts by itself until the user writes.
func TestARewoundChatIsQuiet(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Command{Command: server, Wait: 1}}, fake.Reply{fake.Text("It runs.")}, fake.Reply{fake.Text("Go on.")})
	c := b.create()
	c.say("Serve")
	c.ends(1)
	at := find(t, c.history(), calls("c1"))
	c.rewind(at)
	b.touch("stop")
	c.wait("end of c1", func(events []Event) bool { return endedCommands(events) == 1 })
	c.do(func() {
		if c.turn != nil {
			t.Error("a turn began")
		}
	})
	b.must(c.Continue(t.Context())) // after the commands, so without a note to go on
	c.ends(2)
	posts := b.posts()
	last := blocks(t, posts[len(posts)-1])
	if len(last) != 5 || !strings.Contains(last[4], `status=\"failed\"`) {
		t.Errorf("the model got %q", last)
	}
	c.sameWhenReadBack()
}

// What another program did in the meantime counts, not what a screen shows.
func TestAPointThatIsGone(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Text("One.")}, fake.Reply{fake.Text("Two.")})
	c := b.create()
	c.say("Bake")
	c.ends(1)
	c.say("Slice")
	c.ends(2)
	stale := c.history()
	other, err := newHarness(b.config, b.memory.Store())
	b.must(err)
	s, err := other.Open(t.Context(), c.id)
	b.must(err)
	if _, err := s.Rewind(t.Context(), find(t, stale, says("Slice"))); err != nil {
		t.Fatal(err)
	}
	b.must(other.Close(t.Context()))
	before := len(readLog(t, c.dir))
	for _, e := range stale[len(stale)-4:] {
		if _, err := c.Rewind(t.Context(), e.N); !errors.Is(err, ErrPoint) {
			t.Errorf("back to %d: %v", e.N, err)
		}
	}
	if after := len(readLog(t, c.dir)); after != before {
		t.Errorf("%d records were written", after-before)
	}
	if got := script(c.history()); !strings.HasSuffix(got, "end done\nrewind") { // the screen catches up
		t.Errorf("the chat is\n%s", got)
	}

	c.do(func() { b.must(c.load()) })
	defer c.do(c.unload)
	third, err := newHarness(b.config, b.memory.Store())
	b.must(err)
	s, err = third.Open(t.Context(), c.id)
	b.must(err)
	if _, busy := errors.AsType[*BusyError](func() error { _, err := s.Rewind(context.Background(), 3); return err }()); !busy {
		t.Error("another program could rewind")
	}
	b.must(third.Close(t.Context()))
}

// A rewind is the way out of a chat whose image is gone from the disk.
func TestRewindWithoutTheImage(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Text("Yes.")})
	c := b.create()
	b.must(c.Send(t.Context(), Prompt{Text: "Look", Images: []Image{{Type: "image/png", Data: []byte("rye")}}}))
	c.ends(1)
	b.must(os.RemoveAll(filepath.Join(c.dir, "img")))
	if got := c.rewind(find(t, c.history(), says("Look"))); got.Text != "Look" || got.Images != nil {
		t.Errorf("got %+v", got)
	}
	if answered, err := view.Answered(readLog(t, c.dir)); answered || err == nil {
		t.Error("something is left of the chat")
	}
}
