package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/afrase/deshi/fake"
)

func TestAMessageInATurn(t *testing.T) {
	first, last := make(chan struct{}), make(chan struct{})
	b := newBakery(
		t, nil,
		fake.Reply{fake.Text("I'll look."), fake.Silence(first), fake.Command{Command: "echo rye"}, fake.Command{Command: "echo oat"}},
		fake.Reply{fake.Text("Done."), fake.Silence(last)},
		fake.Reply{fake.Text("Port 4000.")},
	)
	b.time.stop() // no command is slow
	c := b.create()
	if taken, err := c.Steer(t.Context(), Prompt{Text: "Hello?"}); taken || err != nil {
		t.Errorf("a quiet chat took it: %v, %v", taken, err)
	}
	c.say("Start the server")
	steer := func(id string) <-chan bool {
		waits, answer := 0, make(chan bool, 1)
		c.do(func() { waits = len(c.turn.steers) })
		go func() {
			taken, err := c.Steer(t.Context(), Prompt{ID: id, Text: "Message " + id + "."})
			if err != nil {
				t.Error(err)
			}
			answer <- taken
		}()
		for now := waits; now == waits; { // it waits in the turn
			c.do(func() { now = len(c.turn.steers) })
		}
		return answer
	}
	c.wait("text", func(events []Event) bool { return count[Text](events, nil) > 0 })
	a, z := steer("a"), steer("b")
	close(first)
	if !<-a || !<-z {
		t.Error("the messages were not taken")
	}
	c.wait("answer", func(events []Event) bool { return count(events, func(x Text) bool { return x.Text == "Done." }) > 0 })
	a = steer("c") // the model is done already
	close(last)
	if !<-a {
		t.Error("the last message was not taken")
	}
	c.ends(1)
	want := `result c1 ended rye
[exit 0, T s]
command
result c2 ended oat
[exit 0, T s]
input Message a.
input Message b.
request
reply end Done.
input Message c.
request
reply end Port 4000.
end done`
	events := c.closeAndCompare()
	if got := told(events); !strings.HasSuffix(got, want) {
		t.Errorf("got\n%s", got)
	}
	if n := count(events, func(in Input) bool { return in.Steered && in.ID != "" }); n != 3 {
		t.Errorf("%d messages say that they were steered", n)
	}
	b.checkPrefixes()
}

func TestAMessageBehindALongCommand(t *testing.T) {
	b := newBakery(
		t, nil,
		fake.Reply{fake.Command{Command: server}, fake.Command{Command: "touch never"}},
		fake.Reply{fake.Text("It builds.")}, fake.Reply{fake.Text("It is over.")},
	)
	c := b.create()
	b.time.stop()
	c.say("Build it")
	c.wait("output", func(events []Event) bool { return count[Output](events, nil) > 0 })
	answer := make(chan bool)
	go func() {
		taken, err := c.Steer(t.Context(), Prompt{Text: "Use rye."})
		if err != nil {
			t.Error(err)
		}
		answer <- taken
	}()
	for len(b.time.asked()) == 0 {
		time.Sleep(time.Millisecond)
	}
	if waits := b.time.asked(); waits[0] != 10*time.Second {
		t.Errorf("it waits %s", waits)
	}
	b.time.run()
	if !<-answer {
		t.Error("the message was not taken")
	}
	c.ends(1)
	b.touch("stop")
	c.ends(2)
	got := told(c.closeAndCompare())
	if !strings.Contains(got, "result c2 not run [not run: the command before it is still running]\ninput Use rye.\nrequest") {
		t.Errorf("got\n%s", got)
	}
	if strings.Contains(got, "stopped") {
		t.Errorf("a command was cut short:\n%s", got)
	}
}

// Each message waits its own ten seconds, whatever becomes of the others.
func TestAMessageThatWasTakenBackHurriesNothing(t *testing.T) {
	b := newBakery(
		t, nil,
		fake.Reply{fake.Command{Command: server}, fake.Command{Command: strings.ReplaceAll(server, "stop", "over")}},
		fake.Reply{fake.Text("It builds.")}, fake.Reply{fake.Text("It is over.")},
	)
	c := b.create()
	b.time.stop()
	c.say("Build it")
	output := func(call string) {
		c.wait("output of "+call, func(events []Event) bool { return count(events, func(o Output) bool { return o.Call == call }) > 0 })
	}
	output("c1")
	asked := 0
	steer := func(text string) (takeBack func(), answer chan bool) {
		ctx, cancel := context.WithCancel(t.Context())
		answer = make(chan bool, 1)
		go func() {
			taken, err := c.Steer(ctx, Prompt{Text: text})
			if !errors.Is(err, ctx.Err()) {
				t.Error(err)
			}
			answer <- taken
		}()
		for asked++; len(b.time.asked()) < asked; {
			time.Sleep(time.Millisecond)
		}
		return func() {
			cancel()
			if <-answer {
				t.Errorf("%q was taken", text)
			}
		}, answer
	}
	takeBack, _ := steer("Use rye.")
	first := b.time.take(0) // already firing when the message is taken back
	takeBack()
	takeBack, _ = steer("Use oat.")
	_, taken := steer("Use corn.")
	handed := false
	c.do(func() { c.turn.handOver = func() { handed = true } })
	first()
	if handed {
		t.Error("the first message still hurried the command")
	}

	b.touch("stop")
	output("c2")
	takeBack()
	b.time.run()
	if !<-taken {
		t.Error("the last message was not taken")
	}
	c.ends(1)
	b.touch("over")
	c.ends(2)
	if got := told(c.closeAndCompare()); !strings.Contains(got, "result c2 running") {
		t.Errorf("got\n%s", got)
	}
}

func TestAMessageBetweenTwoTries(t *testing.T) {
	b := newBakery(t, nil, overloaded, fake.Reply{fake.Text("Rye it is.")})
	c := b.create()
	b.time.stop()
	c.say("Bake")
	c.wait("void", func(events []Event) bool { return count[RequestVoid](events, nil) == 1 })
	if taken, err := c.Steer(t.Context(), Prompt{Text: "Use rye."}); !taken || err != nil {
		t.Errorf("got %v, %v", taken, err)
	}
	b.time.run()
	c.ends(1)
	if got := script(c.closeAndCompare()); !strings.HasSuffix(got, "void overloaded, again\ninput Use rye.\nrequest\nreply end Rye it is.\nend done") {
		t.Errorf("got\n%s", got)
	}
}

// A message that isn't taken is nowhere in the chat.
func TestAMessageIsNotTaken(t *testing.T) {
	for name, end := range map[string]func(c *chat, cancel func()){
		"the user stops":      func(c *chat, _ func()) { c.stops() },
		"the chat is closed":  func(c *chat, _ func()) { c.b.must(c.Close(c.b.t.Context())) },
		"the caller gives up": func(_ *chat, cancel func()) { cancel() },
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, fake.Reply{fake.Text("Hm"), fake.Silence(nil)})
			c := b.create()
			c.say("Bake")
			c.wait("text", func(events []Event) bool { return count[Text](events, nil) > 0 })
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			type answer struct {
				taken bool
				err   error
			}
			answers := make(chan answer)
			go func() {
				taken, err := c.Steer(ctx, Prompt{Text: "Use rye."})
				answers <- answer{taken, err}
			}()
			for waits := 0; waits == 0; {
				c.do(func() { waits = len(c.turn.steers) })
			}
			end(c, cancel)
			if a := <-answers; a.taken || !errors.Is(a.err, ctx.Err()) {
				t.Errorf("got %+v", a)
			}
			b.must(c.Close(t.Context()))
			if got := script(eventsOf(readLog(t, c.dir))); strings.Contains(got, "rye") {
				t.Errorf("got\n%s", got)
			}
		})
	}
}

// Messages, stops and ends fall together. A message that was taken is in the
// chat once, any other isn't.
func TestMessagesAreNeverLostOrDoubled(t *testing.T) {
	b := newBakery(t, nil)
	b.time.stop() // no command is slow
	c := b.create()
	const rounds = 20
	sent := map[string]bool{}
	for i := range rounds {
		b.server.Add(fake.Reply{fake.Command{Command: "echo rye"}}, fake.Reply{fake.Text("Yes.")}, fake.Reply{fake.Text("Yes.")}, fake.Reply{fake.Text("Yes.")})
		c.say("Bake")
		var mu sync.Mutex
		var all sync.WaitGroup
		for j := range 3 {
			id := fmt.Sprintf("m%d.%d.", i, j)
			all.Go(func() {
				time.Sleep(time.Duration(i*j) * time.Millisecond)
				ctx, cancel := context.WithTimeout(t.Context(), time.Duration(10+i)*time.Millisecond)
				defer cancel()
				taken, err := c.Steer(ctx, Prompt{ID: id, Text: "And " + id})
				if taken && err != nil {
					t.Errorf("taken and %v", err)
				}
				mu.Lock()
				defer mu.Unlock()
				sent[id] = taken
			})
		}
		if i%3 == 0 {
			time.Sleep(time.Duration(i) * time.Millisecond)
			b.must(c.Stop(t.Context()))
		}
		all.Wait()
		c.ends(i + 1)
	}
	events := c.closeAndCompare()
	for id, taken := range sent {
		if n := count(events, func(in Input) bool { return in.ID == id }); n > 1 || (n == 1) != taken {
			t.Errorf("%s was taken: %v. It is there %d times", id, taken, n)
		}
	}
}
