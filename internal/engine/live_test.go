package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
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

// other opens the chat in another program, one that shares nothing but the files.
func (c *chat) other() *chat {
	t := c.b.t
	t.Helper()
	h, err := newHarness(c.b.config, c.b.memory.Store())
	c.b.must(err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := h.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	s, err := h.Open(t.Context(), c.id)
	c.b.must(err)
	return (&bakery{Harness: h, t: t, memory: c.b.memory}).watch(s)
}

// letsGo waits until another program can go on with the chat. The end of a turn is
// told a moment before that, by the goroutine that then lets go of the chat.
func (c *chat) letsGo() { c.do(func() {}) }

func highest(events []Event) int64 { return events[len(events)-1].N }

// What another program has added since the chat was opened belongs to it. Whoever
// goes on from there gets each event once.
func TestAnotherProgramWorksInTheChat(t *testing.T) {
	never := make(chan struct{})
	b := newBakery(t, nil, yes, yes, fake.Reply{fake.Command{Command: "echo rye"}}, fake.Reply{fake.Text("Half"), fake.Silence(never)}, yes)
	c := b.create()
	c.asks("One")
	other := c.other()
	c.asks("Two")
	if got, want := script(other.history()), script(c.history()); got != want || strings.Count(got, "end done") != 2 {
		t.Errorf("after a turn it has\n%s\nnot\n%s", got, want)
	}
	b.must(c.SetOptions(t.Context(), Options{Connection: "work", Model: "gardener-1"}))
	if o := other.Options(); o.Model != "gardener-1" {
		t.Errorf("the options are %+v", o)
	}

	// In the middle of a turn, and of a line that is being written.
	c.say("Three")
	c.wait("piece", func(events []Event) bool {
		return count[Text](events, func(p Text) bool { return p.Text == "Half" }) > 0
	})
	file, err := os.OpenFile(filepath.Join(c.dir, "log.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	b.must(err)
	whole, err := file.Stat()
	b.must(err)
	_, err = file.WriteString(`{"n":`)
	b.must(err)
	seen := other.history()
	if got, want := script(seen), script(c.history()); got != want || !strings.HasSuffix(got, "\nrequest") {
		t.Errorf("in a turn it has\n%s\nnot\n%s", got, want)
	}
	b.must(errors.Join(file.Truncate(whole.Size()), file.Close()))

	late := &bakery{Harness: other.b.Harness, t: t}
	rest := late.watchFrom(other.Session, highest(seen)+1)
	b.must(c.Stop(t.Context()))
	c.ends(3)
	c.letsGo()
	other.asks("Four")
	rest.ends(4)
	if got, want := script(append(seen, rest.events()...)), script(c.history()); got != want {
		t.Errorf("one after the other they are\n%s\nnot\n%s", got, want)
	}
	if got, want := script(other.events()), script(c.history()); got != want {
		t.Errorf("a reader from the start got\n%s\nnot\n%s", got, want)
	}
}

// A message that fails because the log can't be read has not counted what is in it.
func TestALogThatCouldNotBeRead(t *testing.T) {
	b := newBakery(t, nil, yes, yes)
	c := b.create()
	c.asks("One")
	c.letsGo()
	c.other().asks("Two")
	file := filepath.Join(c.dir, "log.jsonl")
	b.must(os.Chmod(file, 0))
	if err := c.Send(t.Context(), Prompt{Text: "Three"}); err == nil {
		t.Fatal("the message was taken")
	}
	b.must(os.Chmod(file, 0o600))
	if got := script(c.history()); strings.Count(got, "end done") != 2 {
		t.Errorf("it has\n%s", got)
	}
}

// A write of this program may still fail and be taken back. So nobody is shown a
// record before it is passed on.
func TestARecordThatIsNotPassedOnYet(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Command{Command: "sleep 60", Wait: 1}}, yes)
	c := b.create()
	c.asks("Bake") // the command runs on, so the chat is still in use
	seen := c.history()
	l, _, err := log.Open(c.dir)
	b.must(err)
	_, err = l.Append(log.Options{Connection: "work", Model: "baker-2"})
	b.must(errors.Join(err, l.Close()))
	if got := c.history(); highest(got) != highest(seen) || c.Options().Model != "baker-1" {
		t.Errorf("it has\n%s", script(got))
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

// A refresh can cross a whole local write, including a rollback. Seeing the
// same count and a free log again is not enough to trust that read.
func TestHistoryAfterAnInterveningWriter(t *testing.T) {
	b := newBakery(t, nil, yes)
	c := b.create()
	before, err := c.recorded(t.Context())
	b.must(err)
	c.live.mu.Lock()
	ownership := c.live.ownership
	c.live.mu.Unlock()
	c.asks("Bake")
	c.do(func() {}) // the end is visible before the owner releases the log
	after, err := c.recorded(t.Context())
	b.must(err)
	c.live.mu.Lock()
	now := c.live.ownership
	c.live.mu.Unlock()
	if c.live.publish(before, 1, now) {
		t.Fatal("a slower reader replaced the longer log")
	}
	unpublished := view.With(after, log.Options{Model: "discarded"})
	if c.live.publish(unpublished, 1, ownership) {
		t.Fatal("a refresh that crossed a local write was published")
	}
	if highest(c.history()) != int64(len(after)) || c.Options().Model == "discarded" {
		t.Fatal("the discarded record was shown")
	}
}

func TestCancelledHistoryRefresh(t *testing.T) {
	b := newBakery(t, nil, yes)
	c := b.create()
	other := c.other()
	c.asks("Bake")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if events, err := other.stands(ctx); !errors.Is(err, context.Canceled) || events != nil {
		t.Errorf("a cancelled refresh gave %d events and %v", len(events), err)
	}
	if got := script(other.history()); got != script(c.history()) {
		t.Errorf("the next refresh gave %s", got)
	}
}

// The file can reach its final size before a new record is published.
// Simulate that interval by holding back the newline at the same offset, under
// the mark that a writer leaves for so long.
func TestHistoryRefreshAtTheSameSize(t *testing.T) {
	b := newBakery(t, nil)
	c := b.create()
	other := c.other()
	other.wait("the initial options", func(events []Event) bool { return len(events) == 2 })

	size, err := c.logSize()
	b.must(err)
	f, err := os.OpenFile(filepath.Join(c.dir, "log.jsonl"), os.O_WRONLY, 0)
	b.must(err)
	defer f.Close()                                                    //nolint:errcheck // each write is checked
	setLock := map[string]int{"darwin": 90, "linux": 37}[runtime.GOOS] // F_OFD_SETLK
	mark := func(kind int16) {
		b.must(unix.FcntlFlock(f.Fd(), setLock, &unix.Flock_t{Type: kind, Start: size}))
	}
	mark(unix.F_WRLCK)
	const line = `{"n":3,"k":"options","connection":"work","model":"gardener-1"} `
	_, err = f.WriteAt([]byte(line), size)
	b.must(err)
	if seen := other.history(); highest(seen) != 2 {
		t.Fatalf("the unfinished line appeared in history: %s", script(seen))
	}
	_, err = f.WriteAt([]byte("\n"), size+int64(len(line))-1)
	b.must(err)
	mark(unix.F_UNLCK)
	if got := other.Options().Model; got != "gardener-1" {
		t.Fatalf("the updated model is %q", got)
	}
	other.wait("the published options", func(events []Event) bool { return len(events) >= 3 })
	if got, want := other.events(), other.history(); len(got) != 3 || !reflect.DeepEqual(got, want) {
		t.Errorf("events gave %s, history gave %s", script(got), script(want))
	}
}

// The last line may stay as it is for long, and nobody wants to read a long chat
// again each time for that.
func TestABadLastLineIsReadOnce(t *testing.T) {
	for name, line := range map[string]string{"torn": `{"n":3,"k":"opt`, "broken": "{rye}\n"} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil)
			c := b.create()
			other := c.other()
			other.wait("the initial options", func(events []Event) bool { return len(events) == 2 })
			f, err := os.OpenFile(filepath.Join(c.dir, "log.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
			b.must(err)
			_, err = f.WriteString(line)
			b.must(errors.Join(err, f.Close()))
			for i, want := range []int{2, 0} {
				if records, err := other.catchUp(); err != nil || len(records) != want {
					t.Errorf("look %d read %d records, %v, want %d", i+1, len(records), err, want)
				}
			}
		})
	}
}
