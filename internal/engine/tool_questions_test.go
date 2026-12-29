package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/afrase/deshi/fake"
)

// What stands behind a question to the user in the same reply was written
// before the answer, so it doesn't run, however the question ends.
func TestNothingRunsBehindAQuestion(t *testing.T) {
	const behind = "\nresult c2 not run [not run: the call before it is a question to the user]\nresult c3 not run [not run: the call before it is a question to the user]\n"
	question := uses(`{"server":"shop","tool":"ask","arguments":{}}`)
	waits := func(ctx context.Context) (ToolResult, error) {
		<-ctx.Done()
		return ToolResult{}, ctx.Err()
	}
	for name, c := range map[string]struct {
		call   fake.Part
		answer func(context.Context) (ToolResult, error)
		while  func(*chat) // the question is open
		want   string
	}{
		"answered": {
			question, func(context.Context) (ToolResult, error) { return ToolResult{Text: "The user answered: no"}, nil }, nil,
			"result c1 ended The user answered: no\n[done in T s]" + behind + "request\nreply end Fine.",
		},
		"it broke off": {
			question, func(context.Context) (ToolResult, error) { return ToolResult{}, errors.New("no window") }, nil,
			"result c1 unknown [broke off after T s: no window. It may or may not have been done]" + behind + "request\nreply end Fine.",
		},
		"a message instead": {
			question, waits, func(c *chat) {
				if taken, err := c.Steer(c.b.t.Context(), Prompt{Text: "Keep it."}); !taken || err != nil {
					c.b.t.Errorf("the message was taken: %v, %v", taken, err)
				}
			},
			"result c1 stopped [taken back: the user sent a message instead]" + behind + "input Keep it.\nrequest\nreply end Fine.",
		},
		"Stop": {
			question, waits, func(c *chat) { c.b.must(c.Stop(c.b.t.Context())) },
			"result c1 stopped [stopped by the user after T s. It may or may not have been done]" +
				"\nresult c2 not run [not run: the user pressed Stop]\nresult c3 not run [not run: the user pressed Stop]\nend stopped",
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, fake.Reply{fake.Text("Drop it?"), c.call, fake.Command{Command: "touch never"}, question}, fake.Reply{fake.Text("Fine.")})
			b.time.stop() // the question must not wait for the seconds that a command gets
			chat := b.create()
			open := make(chan struct{}, 1)
			server := newOven(func(ctx context.Context, _ string) (ToolResult, error) {
				open <- struct{}{}
				return c.answer(ctx)
			})
			server.name, server.tools = "shop", []Tool{{Name: "ask", Asks: true}}
			chat.Serve(server)
			chat.say("Tidy up")
			<-open
			if c.while != nil {
				c.while(chat)
			}
			chat.ends(1)
			if got := told(chat.closeAndCompare()); !strings.Contains(got, "\ncommand\n"+c.want) {
				t.Errorf("got\n%s", got)
			}
			if _, err := os.Stat(filepath.Join(b.folder, "never")); err == nil {
				t.Error("the command ran")
			}
			if n := len(server.called()); n != 1 {
				t.Errorf("it was asked %d times", n)
			}
			b.checkPrefixes()
		})
	}
}

// Nor does it run if the question was never put, because the model gave the
// tool no arguments or wrong ones: it still means to ask.
func TestNothingRunsBehindAQuestionThatWasNotPut(t *testing.T) {
	for name, c := range map[string]struct{ call, want string }{
		"no arguments":        {`{"server":"shop","tool":"ask"}`, "ended"},
		"another argument":    {`{"server":"shop","tool":"ask","arguments":{"text":"Drop it?"}}`, "not run"},
		"arguments as a text": {`{"server":"shop","tool":"ask","arguments":"Drop it?"}`, "not run"},
		"only a list":         {`{"server":"shop"}`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, fake.Reply{uses(c.call), fake.Command{Command: "touch ran"}}, fake.Reply{fake.Text("Fine.")})
			chat := b.create()
			server := newOven(nil)
			server.name = "shop"
			server.tools = []Tool{{Name: "ask", Asks: true, Schema: []byte(`{"type":"object","properties":{"question":{"type":"string"}},"required":["question"]}`)}}
			chat.Serve(server)
			chat.asks("Tidy up")
			_, err := os.Stat(filepath.Join(b.folder, "ran"))
			got := told(chat.closeAndCompare())
			if c.want == "" { // that is no question
				if err != nil {
					t.Errorf("the command did not run:\n%s", got)
				}
				return
			}
			if err == nil || !strings.Contains(got, "\nresult c1 "+c.want+" shop: ask\n") ||
				!strings.Contains(got, "\nresult c2 not run [not run: the call before it is a question to the user]\nrequest\n") {
				t.Errorf("got\n%s", got)
			}
			if calls := server.called(); calls != nil {
				t.Errorf("it was asked %q", calls)
			}
		})
	}
}

// A message that is there already leaves nothing to ask.
func TestAMessageBeforeAQuestion(t *testing.T) {
	hold := make(chan struct{})
	b := newBakery(
		t, nil,
		fake.Reply{
			fake.Text("Hm."), fake.Silence(hold), fake.Command{Command: "echo rye"},
			uses(`{"server":"shop","tool":"ask","arguments":{}}`), fake.Command{Command: "touch never"},
		},
		fake.Reply{fake.Text("Fine.")},
	)
	b.time.stop()
	c := b.create()
	server := newOven(nil)
	server.name, server.tools = "shop", []Tool{{Name: "ask", Asks: true}}
	c.Serve(server)
	c.say("Tidy up")
	c.wait("text", func(events []Event) bool { return count[Text](events, nil) > 0 })
	answer := make(chan bool)
	go func() {
		taken, err := c.Steer(t.Context(), Prompt{Text: "Keep it."})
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
	want := "command\nresult c1 ended rye\n[exit 0, T s]\nresult c2 not run [not run: the user has sent a message]\n" +
		"result c3 not run [not run: the call before it is a question to the user]\ninput Keep it.\nrequest\nreply end Fine.\nend done"
	if got := told(c.closeAndCompare()); !strings.HasSuffix(got, want) {
		t.Errorf("got\n%s", got)
	}
	if calls := server.called(); calls != nil {
		t.Errorf("it was asked %q", calls)
	}
}

// Any other call goes on: it can't go to the background, and the message waits.
func TestAMessageDuringACall(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{uses(`{"server":"oven","tool":"clean","arguments":{}}`)}, fake.Reply{fake.Text("Fine.")})
	c := b.create()
	hold, open := make(chan struct{}), make(chan struct{}, 1)
	c.Serve(newOven(func(ctx context.Context, _ string) (ToolResult, error) {
		open <- struct{}{}
		select {
		case <-hold:
			return ToolResult{Text: "Clean."}, nil
		case <-ctx.Done():
			return ToolResult{}, ctx.Err()
		}
	}))
	b.time.stop()
	c.say("Clean it")
	<-open
	answer := make(chan bool)
	go func() {
		taken, err := c.Steer(t.Context(), Prompt{Text: "Use soap."})
		answer <- taken && err == nil
	}()
	for waits := 0; waits == 0; {
		c.do(func() { waits = len(b.time.asked()) })
	}
	b.time.run()    // the ten seconds of a command
	c.do(func() {}) // are over
	close(hold)
	if !<-answer {
		t.Error("the message was not taken")
	}
	c.ends(1)
	if got := told(c.closeAndCompare()); !strings.HasSuffix(got, "result c1 ended Clean.\n[done in T s]\ninput Use soap.\nrequest\nreply end Fine.\nend done") {
		t.Errorf("got\n%s", got)
	}
}

// If the program dies between the records of the question and of what stands
// behind it, the model must not read that the latter may have run.
func TestACrashBehindAQuestion(t *testing.T) {
	for name, call := range map[string]string{
		"answered": `{"server":"shop","tool":"ask","arguments":{}}`,
		"not put":  `{"server":"shop","tool":"ask"}`,
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, fake.Reply{uses(call), fake.Command{Command: "touch never"}}, fake.Reply{fake.Text("Fine.")})
			c := b.create()
			server := newOven(nil)
			server.name, server.tools = "shop", []Tool{{Name: "ask", Asks: true}}
			c.Serve(server)
			c.asks("Tidy up")
			b.must(c.Close(t.Context()))
			path := filepath.Join(c.dir, "log.jsonl")
			whole, err := os.ReadFile(path)
			b.must(err)
			before, _, _ := strings.Cut(string(whole), `"k":"result","call":"c2"`)
			b.must(os.WriteFile(path, []byte(before), 0o600)) // the rest of that line is void
			s, err := b.Open(t.Context(), c.id)
			b.must(err)
			if got := script(b.watch(s).history()); !strings.HasSuffix(got, "\nresult c2 not run [not run: the call before it is a question to the user]\nend interrupted") {
				t.Errorf("got\n%s", got)
			}
		})
	}
}

// A message that isn't the user's answers no question of theirs: one that is
// there before the question, and one that comes while it is open, wait until
// they have answered.
func TestAnotherMessageLeavesTheQuestion(t *testing.T) {
	hold := make(chan struct{})
	b := newBakery(
		t, nil,
		fake.Reply{fake.Text("Hm."), fake.Silence(hold), uses(`{"server":"shop","tool":"ask","arguments":{}}`)},
		fake.Reply{fake.Text("Fine.")},
	)
	b.time.stop()
	c := b.create()
	open, reply := make(chan struct{}, 1), make(chan struct{})
	server := newOven(func(ctx context.Context, _ string) (ToolResult, error) {
		open <- struct{}{}
		select {
		case <-reply:
			return ToolResult{Text: "The user answered: no"}, nil
		case <-ctx.Done():
			return ToolResult{}, ctx.Err()
		}
	})
	server.name, server.tools = "shop", []Tool{{Name: "ask", Asks: true}}
	c.Serve(server)
	c.say("Tidy up")
	c.wait("text", func(events []Event) bool { return count[Text](events, nil) > 0 })
	answers := make(chan bool, 2)
	steer := func(text string, waiting int) {
		go func() {
			taken, err := c.Steer(t.Context(), Prompt{Text: text, Cause: "chat"})
			answers <- taken && err == nil
		}()
		for waits := 0; waits < waiting; {
			c.do(func() { waits = len(c.turn.steers) })
		}
	}
	steer("The beds are dug.", 1)
	close(hold)
	<-open
	steer("The seeds are in.", 2)
	close(reply)
	for range 2 {
		if !<-answers {
			t.Error("a message was not taken")
		}
	}
	c.ends(1)
	want := "command\nresult c1 ended The user answered: no\n[done in T s]\ninput The beds are dug.\ninput The seeds are in.\nrequest\nreply end Fine.\nend done"
	if got := told(c.closeAndCompare()); !strings.HasSuffix(got, want) {
		t.Errorf("got\n%s", got)
	}
}

// slowOnce is an oven that is slow to say what tools it has, once it is told to
// be, the first time it is asked.
type slowOnce struct {
	*oven
	slow   atomic.Bool
	asked  chan struct{}
	answer chan struct{}
}

func (s *slowOnce) Tools(ctx context.Context) (string, []Tool, error) {
	if s.slow.CompareAndSwap(true, false) {
		close(s.asked)
		<-s.answer
	}
	return s.oven.Tools(ctx)
}

// So does one that comes while the question is looked up, also once the seconds
// that a command would get are over.
func TestAnotherMessageAsAQuestionIsLookedUp(t *testing.T) {
	hold := make(chan struct{})
	b := newBakery(
		t, nil,
		fake.Reply{fake.Text("Hm."), fake.Silence(hold), uses(`{"server":"shop","tool":"ask","arguments":{}}`)},
		fake.Reply{fake.Text("Fine.")},
	)
	b.time.stop()
	c := b.create()
	open, reply := make(chan struct{}, 1), make(chan struct{})
	server := &slowOnce{asked: make(chan struct{}), answer: make(chan struct{})}
	server.oven = newOven(func(ctx context.Context, _ string) (ToolResult, error) {
		open <- struct{}{}
		select {
		case <-reply:
			return ToolResult{Text: "The user answered: no"}, nil
		case <-ctx.Done():
			return ToolResult{}, ctx.Err()
		}
	})
	server.name, server.tools = "shop", []Tool{{Name: "ask", Asks: true}}
	c.Serve(server)
	c.say("Tidy up")
	c.wait("text", func(events []Event) bool { return count[Text](events, nil) > 0 })
	server.slow.Store(true)
	close(hold)
	<-server.asked
	answer := make(chan bool)
	go func() {
		taken, err := c.Steer(t.Context(), Prompt{Text: "The beds are dug.", Cause: "chat"})
		answer <- taken && err == nil
	}()
	for waits := false; !waits; {
		c.do(func() { waits = len(c.turn.steers) > 0 && c.turn.steers[0].wait != nil })
	}
	close(server.answer)
	<-open
	b.time.over(len(b.time.pending()) - 1)
	close(reply)
	if !<-answer {
		t.Error("the message was not taken")
	}
	c.ends(1)
	want := "command\nresult c1 ended The user answered: no\n[done in T s]\ninput The beds are dug.\nrequest\nreply end Fine.\nend done"
	if got := told(c.closeAndCompare()); !strings.HasSuffix(got, want) {
		t.Errorf("got\n%s", got)
	}
}
