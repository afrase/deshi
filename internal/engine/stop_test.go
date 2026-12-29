package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/afrase/deshi/fake"
)

// stops ends the turn by Stop and checks that its end is in the log by then.
func (c *chat) stops() {
	c.b.t.Helper()
	c.b.must(c.Stop(c.b.t.Context()))
	records := readLog(c.b.t, c.dir)
	if end := script(eventsOf(records[len(records)-1:])); end != "end stopped" {
		c.b.t.Errorf("after Stop the log ends with %q", end)
	}
}

func TestStopInAReply(t *testing.T) { both(t, testStopInAReply) }

func testStopInAReply(t *testing.T, over API) {
	b := newBakery(
		t, nil,
		fake.Reply{fake.Thinking("Hm"), fake.Text("Welcome"), fake.Text(" back."), fake.Silence(nil)},
		fake.Reply{fake.Text("Slicing"), fake.Command{Command: "touch ran"}, fake.Silence(nil)},
		fake.Reply{fake.Text("On it.")},
	)
	b.over(over)
	c := b.create()
	b.must(c.Stop(t.Context())) // nothing runs
	for turn, text := range []string{"back.", "Slicing"} {
		c.say("Bake")
		c.wait(text, func(events []Event) bool {
			return count(events, func(x Text) bool { return strings.Contains(x.Text, text) }) > 0
		})
		c.stops()
		c.ends(turn + 1)
	}
	b.must(c.Continue(t.Context()))
	c.ends(3)
	got := script(c.closeAndCompare())
	want := "reply  Slicing\nend stopped\nturn\ninput <note kind=\"continue\">Go on from where you stopped.</note>|\nrequest\nreply end On it.\nend done"
	if !strings.HasSuffix(got, want) || !strings.Contains(got, "reply  Welcome\n\n back.\nend stopped\nturn\ninput Bake") {
		t.Errorf("got\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(b.folder, "ran")); err == nil {
		t.Error("half a reply ran a command")
	}
	b.checkPrefixes()
}

// A command with children that don't care for a polite signal.
const stubborn = `trap "" TERM; (until [ $SECONDS -gt 60 ]; do sleep 0.02; done) & echo ready; until [ $SECONDS -gt 60 ]; do sleep 0.02; done`

func TestStopInACommand(t *testing.T) {
	b := newBakery(
		t, nil,
		fake.Reply{fake.Command{Command: server, Wait: 1}},
		fake.Reply{fake.Command{Command: stubborn}, fake.Command{Command: "touch never"}},
		fake.Reply{fake.Text("Yes.")},
	)
	c := b.create()
	c.say("Start two")
	c.wait("second server", func(events []Event) bool { return count(events, func(o Output) bool { return o.Call == "c2" }) > 0 })
	c.stops()
	pid := 0
	for _, r := range eventsOf(readLog(t, c.dir)) {
		if started, ok := r.Body.(CommandStarted); ok && started.Call == "c2" {
			pid = started.PID
		}
	}
	// Its zombies may wait for the system for a moment.
	for until := time.Now().Add(5 * time.Second); syscall.Kill(-pid, 0) == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(until) {
			t.Fatalf("the group %d lives", pid)
		}
	}
	if running := c.Running(); len(running) != 1 || running[0].Call != "c1" {
		t.Errorf("running is %+v", running)
	}
	// Its end starts nothing now.
	b.touch("stop")
	c.wait("end of c1", func(events []Event) bool { return endedCommands(events) == 1 })
	c.say("Go on")
	c.ends(2)
	got := told(c.closeAndCompare())
	want := "result c2 stopped ready\n[stopped by the user after N s]\nresult c3 not run [not run: the user pressed Stop]\nend stopped\nended c1 ended\nturn\ninput <note"
	if !strings.Contains(got, want) {
		t.Errorf("got\n%s", got)
	}
}

func TestStopBetweenTwoTries(t *testing.T) {
	b := newBakery(t, nil, overloaded, fake.Reply{fake.Text("Here.")})
	c := b.create()
	b.time.stop()
	c.say("Bake")
	c.wait("void", func(events []Event) bool { return count[RequestVoid](events, nil) == 1 })
	c.stops()
	b.time.run() // the wait is over, and nobody waits for it
	b.must(c.Continue(t.Context()))
	c.ends(2)
	b.sameBytes(2)
	if got := script(c.closeAndCompare()); strings.Count(got, "input") != 1 {
		t.Errorf("got\n%s", got)
	}
}

func TestStopGivesUpWithItsContext(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Command{Command: stubborn}})
	c := b.create()
	c.say("Start it")
	c.wait("output", func(events []Event) bool { return count[Output](events, nil) > 0 })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	answer := make(chan error, 1)
	go func() { answer <- c.Stop(ctx) }()
	for begun := false; !begun; { // the command goes on for two more seconds
		c.do(func() { begun = c.turn == nil || c.turn.end != nil })
	}
	cancel()
	if err := <-answer; !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	if end := c.ends(1); end.How != "stopped" {
		t.Errorf("it ended as %+v", end)
	}
}

// However Stop falls, the turn ends once and the chat goes on.
func TestStopAtAnyMoment(t *testing.T) { both(t, testStopAtAnyMoment) }

func testStopAtAnyMoment(t *testing.T, over API) {
	b := newBakery(t, nil)
	b.over(over)
	c := b.create()
	const rounds = 30
	for i := range rounds {
		b.server.Add(fake.Reply{fake.Command{Command: "echo rye"}, fake.Command{Command: "echo oat"}}, fake.Reply{fake.Text("Yes.")})
		c.say("Bake")
		time.Sleep(time.Duration(i) * time.Millisecond) // a turn takes about that long
		var both sync.WaitGroup
		for range 2 {
			both.Go(func() {
				if err := c.Stop(t.Context()); err != nil {
					t.Error(err)
				}
			})
		}
		both.Wait()
		c.ends(i + 1)
	}
	got := script(c.closeAndCompare())
	if n := strings.Count(got, "\nend "); n != rounds {
		t.Errorf("%d turns ended %d times:\n%s", rounds, n, got)
	}
}

func TestStopInAChatThatCannotBeWritten(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Command{Command: server}}, fake.Reply{fake.Text("Yes.")})
	c := b.create()
	c.say("Start the server")
	c.wait("output", func(events []Event) bool { return count[Output](events, nil) > 0 })
	c.do(func() { b.must(c.log.Close()) }) // as good as a full disk
	b.must(os.Chmod(filepath.Join(c.dir, "log.jsonl"), 0o400))
	if e, ok := errors.AsType[*Error](c.Stop(t.Context())); !ok || e.Kind != KindNotWritten {
		t.Errorf("got %v", e)
	}
	b.must(os.Chmod(filepath.Join(c.dir, "log.jsonl"), 0o600))
	c.say("And now?")
	c.ends(2)
	if got := told(c.closeAndCompare()); !strings.Contains(got, "result c1 stopped ready\n[stopped by the user after N s]\nend stopped\nturn\ninput And now?") {
		t.Errorf("got\n%s", got)
	}
}
