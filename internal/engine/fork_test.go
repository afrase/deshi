package engine

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
)

func (c *chat) fork(at int64, folder string) *chat {
	c.b.t.Helper()
	s, err := c.Fork(c.b.t.Context(), at, folder)
	c.b.must(err)
	return c.b.watch(s)
}

// last gives the last request that the server got.
func (b *bakery) last() fake.Request {
	posts := b.posts()
	return posts[len(posts)-1]
}

// files gives all files of the chat with what is in them.
func (c *chat) files() map[string]string {
	c.b.t.Helper()
	all := map[string]string{}
	for _, name := range []string{"log.jsonl", "out/*", "img/*"} {
		paths, err := filepath.Glob(filepath.Join(c.dir, filepath.FromSlash(name)))
		c.b.must(err)
		for _, path := range paths {
			data, err := os.ReadFile(path)
			c.b.must(err)
			all[path] = string(data)
		}
	}
	return all
}

// The same message to a chat and to its fork makes the same bytes, whatever
// was done in it. Then they go their own ways.
func TestAForkGoesOnAsTheFirstChatWould(t *testing.T) { both(t, testAForkGoesOnAsTheFirstChatWould) }

func testAForkGoesOnAsTheFirstChatWould(t *testing.T, over API) {
	b := newBakery(
		t, nil,
		fake.Reply{fake.Thinking("Hm"), fake.Command{Command: "echo rye"}}, fake.Reply{fake.Thinking("So"), fake.Text("Rye.")},
		fake.HTTPError{Status: 413, Body: "too large"}, fake.Reply{fake.Thinking("Oh"), fake.Text("Oat.")},
		fake.Reply{fake.Text("The user asks for flour.")}, fake.Reply{fake.Thinking("Yes"), fake.Text("Here.")},
	)
	b.over(over)
	b.must(os.WriteFile(filepath.Join(b.folder, "AGENTS.md"), []byte("Use rye."), 0o600))
	c := b.create()
	b.must(c.Send(t.Context(), Prompt{Text: "Which flour?", Images: []Image{{Type: "image/png", Data: []byte("a loaf")}}}))
	c.ends(1)
	c.say("And here?")
	c.ends(2)
	c.compact("", false)
	c.ends(3)
	c.say("Thanks")
	c.ends(4)
	whole := c.history()
	for name, at := range map[string]int64{
		"all of it":                       0,
		"before the compaction":           find(t, whole, func(r Reply) bool { return r.Text == "Oat." }),
		"before the halving":              find(t, whole, says("And here?")),
		"after the compaction":            find(t, whole, says("Thanks")),
		"in the first turn":               find(t, whole, calls("c1")),
		"before the first message of all": find(t, whole, says("Which flour?")),
	} {
		t.Run(name, func(t *testing.T) {
			before := c.files()
			fork := c.fork(at, "")
			if got := c.files(); !reflect.DeepEqual(got, before) {
				t.Error("the first chat has changed")
			}
			undo := int64(0)
			if at != 0 { // the first chat goes back to the same point
				c.rewind(at)
				undo = find(t, c.history(), func(Rewound) bool { return true })
			}
			stands := func(c *chat) string {
				got := script(c.history())
				return strings.TrimPrefix(strings.TrimSuffix(strings.TrimSuffix(got, "\noptions"), "\nrewind"), "started\noptions")
			}
			if a, b := stands(c), stands(fork); a != b {
				t.Errorf("the fork is\n%s\nand the first chat\n%s", b, a)
			}
			var bodies [][]byte
			for _, chat := range []*chat{c, fork} {
				b.server.Add(fake.Reply{fake.Thinking("Yes"), fake.Text("Go on.")})
				chat.asks("Are you there?")
				bodies = append(bodies, b.last().Body)
			}
			if !bytes.Equal(bodies[0], bodies[1]) {
				t.Errorf("the first chat sent\n%s\nand the fork\n%s", bodies[0], bodies[1])
			}
			fork.sameWhenReadBack()
			if at != 0 {
				c.rewind(undo)
			}
		})
	}
}

// A chat of the first format has a single tool in its first line. It goes on
// with that, and so does its fork.
func TestAForkOfAnOldChat(t *testing.T) {
	writeSkill(t, homeWithSkills(t), "tidy", "Tidies.")
	b := newBakery(t, nil, slices.Repeat([]fake.Step{fake.Reply{fake.Thinking("Hm"), fake.Text("Yes.")}}, 3)...)
	c := b.create()
	b.must(c.Close(t.Context()))
	path := filepath.Join(c.dir, "log.jsonl")
	data, err := os.ReadFile(path)
	b.must(err)
	first, rest, _ := strings.Cut(string(data), "\n")
	first = strings.Replace(first, fmt.Sprintf(`"v":%d`, log.Version), `"v":1`, 1)
	old, _, _ := strings.Cut(strings.Replace(first, `"tools":[`, `"tool":`, 1), `,{"name":"mcp"`)
	old += "}"
	b.must(os.WriteFile(path, []byte(old+"\n"+rest), 0o600))

	s, err := b.Open(t.Context(), c.id)
	b.must(err)
	if s.first.V != 1 || s.first.Tool.Name != "bash" || s.first.Tools != nil {
		t.Fatalf("the old first line is %+v", s.first)
	}
	c = b.watch(s)
	c.Serve(newOven(nil)) // it has no tool for that, so the model isn't told
	c.asks("Bake")
	if got := c.skillNotes(); !strings.Contains(got[0], "- tidy: Tidies.") { // which needs no tool of its own
		t.Errorf("it was told %q", got)
	}
	fork := c.fork(0, "")
	c.asks("And here?")
	fork.asks("And here?")
	b.checkPrefixes()
	if posts := b.posts(); !bytes.Equal(posts[1].Body, posts[2].Body) || strings.Contains(string(posts[1].Body), "oven") ||
		bytes.Contains(posts[1].Body, []byte(`"<context>\n`)) { // the prompt names the tag, but no block has it
		t.Errorf("the chat sent\n%s\nand the fork\n%s", posts[1].Body, posts[2].Body)
	}
}

// asks says something and waits for the end of that turn, whichever number it
// has in a chat that was copied.
func (c *chat) asks(text string) {
	c.b.t.Helper()
	var before int64
	c.do(func() { before = c.live.last() })
	c.say(text)
	c.wait("end", func(events []Event) bool {
		return slices.ContainsFunc(events, func(e Event) bool { _, end := e.Body.(TurnEnded); return end && e.N > before })
	})
}

// A fork in the middle of a turn takes what has finished. The server of the
// first chat stays that one's: whatever happens to the fork, it runs.
func TestAForkLeavesTheFirstChatAlone(t *testing.T) {
	hold := make(chan struct{})
	b := newBakery(
		t, nil,
		fake.Reply{fake.Command{Command: server, Wait: 1}}, fake.Reply{fake.Text("It runs.")},
		fake.Reply{fake.Command{Command: "echo oat"}}, fake.Reply{fake.Text("And"), fake.Silence(hold)},
	)
	c := b.create()
	c.say("Serve")
	c.ends(1)
	c.say("Bake")
	c.wait("text", func(events []Event) bool { return count(events, func(x Text) bool { return x.Text == "And" }) > 0 })
	pid := c.Running()[0].PID
	alive := func(when string) {
		t.Helper()
		if err := syscall.Kill(pid, 0); err != nil || len(c.Running()) != 1 {
			t.Errorf("%s: the server of the first chat is gone: %v", when, err)
		}
	}

	quiet, step := c.fork(0, ""), c.fork(find(t, c.events(), calls("c2")), "")
	if _, err := c.Fork(t.Context(), find(t, c.events(), func(RequestStarted) bool { return true }), ""); !errors.Is(err, ErrPoint) {
		t.Errorf("a fork of half a step: %v", err)
	}
	if got := script(quiet.history()); !strings.HasSuffix(got, "reply end It runs.\nend done\noptions") {
		t.Errorf("without the turn that runs it is\n%s", got)
	}
	if got := script(step.history()); !strings.HasSuffix(took.ReplaceAllString(got, "T s"), "\ncommand\nresult c2 ended oat\n[exit 0, T s]\noptions") {
		t.Errorf("with the finished step it is\n%s", got)
	}
	b.server.Add(fake.Reply{fake.Command{Command: `echo mine; cat "$DESHI_CHAT/out/c1.txt"`}}, fake.Reply{fake.Text("Seen.")})
	quiet.asks("What runs?")
	b.server.Add(fake.Reply{fake.Text("Here.")})
	step.asks("What runs?")
	for name, fork := range map[string]*chat{"quiet": quiet, "step": step} {
		if n := len(fork.Running()); n != 0 {
			t.Errorf("%s: %d commands of the first chat are listed", name, n)
		}
		got := told(fork.history())
		if strings.Count(got, `<job id="c1" status="elsewhere" notify="false">`) != 1 || strings.Contains(got, `input <job id="c1" status="running"`) {
			t.Errorf("%s: the fork was told\n%s", name, got)
		}
		if strings.Contains(got, "<left_out>") != (name == "quiet") { // c2 ran after it
			t.Errorf("%s: the fork was told\n%s", name, got)
		}
	}
	// Both have a command c2 now, each in a file of its own.
	for chat, want := range map[*chat]string{quiet: "mine\nready\n", c: "oat\n", step: "oat\n"} {
		if data, err := os.ReadFile(filepath.Join(chat.dir, "out", "c2.txt")); err != nil || string(data) != want {
			t.Errorf("c2 printed %q, %v", data, err)
		}
	}
	alive("while the forks work")
	quiet.sameWhenReadBack()
	alive("after a fork was closed")

	// A crash of the fork, in its own turn.
	b.must(step.Close(t.Context()))
	l, _, err := log.Open(step.dir)
	b.must(err)
	for _, body := range []log.Body{log.Turn{Turn: 9}, log.Input{Text: "Crash"}} {
		_, err := l.Append(body)
		b.must(err)
	}
	b.must(l.Close())
	s, err := b.Open(t.Context(), step.id)
	b.must(err)
	again := b.watch(s)
	if got := script(again.history()); !strings.HasSuffix(got, "input Crash\nend interrupted") {
		t.Errorf("after a crash the fork is\n%s", got)
	}
	alive("after a crash of a fork")

	// Back before the fork, and in a fork of the fork, it is still not theirs.
	second := again.fork(0, "")
	for _, fork := range []*chat{again, second} {
		fork.rewind(find(t, fork.history(), says("Serve")))
		if got := script(fork.history()); strings.Contains(got, "command") || len(fork.Running()) != 0 {
			t.Errorf("before the server was started a fork is\n%s", got)
		}
		b.server.Add(fake.Reply{fake.Text("Hello.")})
		fork.asks("Hi")
		if got := blocks(t, b.last()); len(got) != 2 || !strings.Contains(got[0], "left out") {
			t.Errorf("then the model got %q", got)
		}
	}
	b.must(second.Close(t.Context()))
	alive("after a fork of a fork")

	close(hold)
	if end := c.ends(2); end.How != "done" {
		t.Errorf("the turn of the first chat ended as %+v", end)
	}
	b.must(b.Delete(t.Context(), c.id))
	b.server.Add(fake.Reply{fake.Command{Command: `cat "$DESHI_CHAT/out/c1.txt"; pwd`}}, fake.Reply{fake.Text("Seen.")})
	again.asks("What did it print?")
	if n := count(again.events(), func(r CommandResult) bool { return strings.HasPrefix(r.Text, "ready\n") && r.Call != "c1" }); n != 1 {
		t.Errorf("without the first chat the fork is\n%s", script(again.history()))
	}
}

// A fork moves to another folder and says so once. The model that was picked
// last counts, also for an older point.
func TestAForkInAnotherFolder(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Text("Yes.")}, fake.Reply{fake.Text("Two.")})
	b.must(os.WriteFile(filepath.Join(b.folder, "AGENTS.md"), []byte("Use rye."), 0o600))
	c := b.create()
	c.say("Bake")
	c.ends(1)
	c.say("Slice")
	c.ends(2)
	at := find(t, c.history(), says("Slice"))
	b.must(c.SetOptions(t.Context(), Options{Connection: "work", Model: "gardener-1"}))

	for text, isNew := range map[string]bool{"Use rye.": false, "Use oat.": true} {
		shed := t.TempDir()
		b.must(os.WriteFile(filepath.Join(shed, "AGENTS.md"), []byte(text), 0o600))
		fork := c.fork(at, shed)
		if o := fork.Options(); o.Model != "gardener-1" {
			t.Errorf("the fork asks %+v", o)
		}
		if info := fork.Info(); info.Folder != shed || info.From != c.id || info.Title != "Bake" {
			t.Errorf("the list has %+v", info)
		}
		b.server.Add(fake.Reply{fake.Command{Command: "pwd"}}, fake.Reply{fake.Text("There.")}, fake.Reply{fake.Text("Yes.")}, fake.Reply{fake.Text("The user moved.")})
		fork.say("Where?")
		fork.ends(2)
		fork.say("Sure?")
		fork.ends(3)
		body := string(b.last().Body)
		note := `<cwd>\n` + shed + `\n</cwd>`
		if strings.Count(body, note) != 1 || strings.Contains(body, "Use oat.") != isNew || strings.Count(body, "Use rye.") != 1 {
			t.Errorf("the model got %s", body)
		}
		if !strings.Contains(body, `"content":"`+shed) {
			t.Errorf("the command ran elsewhere: %s", body)
		}
		// The summary has to say it again.
		fork.compact("", false)
		fork.ends(4)
		if got := compactions(fork.events()); len(got) != 1 || strings.Contains(got[0].Text, note) {
			t.Errorf("the summary is %+v", got)
		}
		b.server.Add(fake.Reply{fake.Text("Here.")})
		fork.say("Where now?")
		fork.ends(5)
		if got := blocks(t, b.last()); !strings.Contains(got[0], `<environment>\ncwd: `+shed+`\n`) || strings.Contains(strings.Join(got, ""), "<cwd>") {
			t.Errorf("then the model got %q", got)
		}
		fork.sameWhenReadBack()
	}
	for _, folder := range []string{"shed", filepath.Join(b.folder, "none"), filepath.Join(b.folder, "AGENTS.md")} {
		if _, err := c.Fork(t.Context(), 0, folder); err == nil {
			t.Errorf("a fork works in %s", folder)
		}
	}
}

// A chat that another program works in can be forked.
func TestAForkOfABusyChat(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Text("One.")}, fake.Reply{fake.Text("Two"), fake.Silence(nil)})
	c := b.create()
	c.say("Bake")
	c.ends(1)
	other, err := newHarness(b.config, b.memory.Store())
	b.must(err)
	s, err := other.Open(t.Context(), c.id)
	b.must(err)
	c.say("Slice")
	c.wait("text", func(events []Event) bool { return count(events, func(x Text) bool { return x.Text == "Two" }) > 0 })
	fork, err := s.Fork(t.Context(), 0, "")
	b.must(err)
	first, ok := readLog(t, fork.dir)[0].Body.(log.Session)
	if !ok || first.From.ID != c.id || first.First.ID != c.id {
		t.Errorf("its first line is %+v", first)
	}
	b.must(fork.SetOptions(t.Context(), Options{Connection: "work", Model: "gardener-1"})) // it is free
	if got := script(eventsOf(readLog(t, fork.dir))); !strings.HasSuffix(got, "reply end One.\nend done"+strings.Repeat("\noptions", 2)) {
		t.Errorf("the fork is\n%s", got)
	}
	b.must(other.Close(t.Context()))
	if _, err := s.Fork(t.Context(), 0, ""); !errors.Is(err, ErrClosed) {
		t.Errorf("a fork of a closed chat: %v", err)
	}
	chats, err := b.List(t.Context(), "")
	if err != nil || len(chats) != 2 || !slices.ContainsFunc(chats, func(i Info) bool { return i.From == c.id && i.Title == "Bake" }) {
		t.Errorf("the list is %+v, %v", chats, err)
	}
}

func TestNewRemovesHalfAFork(t *testing.T) {
	home := t.TempDir()
	half := filepath.Join(home, "sessions", ".new-20261224-120000-abcd")
	if err := os.MkdirAll(half, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, age := range []time.Duration{time.Hour, 25 * time.Hour} {
		then := time.Now().Add(-age)
		if err := os.Chtimes(half, then, then); err != nil {
			t.Fatal(err)
		}
		if _, err := New(Config{Home: home}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(half); (err == nil) != (age == time.Hour) {
			t.Errorf("after %s: %v", age, err)
		}
	}
}
