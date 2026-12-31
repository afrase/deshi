package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/notes"
	"github.com/afrase/deshi/internal/prompts"
	"github.com/afrase/deshi/internal/view"
)

func (c *chat) compact(hint string, plain bool) {
	c.b.t.Helper()
	c.b.must(c.Compact(c.b.t.Context(), hint, plain))
}

// compactions gives those among the events.
func compactions(events []Event) []Compacted {
	var all []Compacted
	for _, e := range events {
		if b, ok := e.Body.(Compacted); ok {
			all = append(all, b)
		}
	}
	return all
}

const summaryEnd = ` The full chat so far is in "$DESHI_CHAT/log.jsonl". A line with "k":"rewind" there means the user took back the lines after number "to". Do not act on those.
</summary>`

func TestCompact(t *testing.T) {
	b := newBakery(
		t, nil,
		fake.Reply{fake.Thinking("Hm"), fake.Command{Command: "echo rye"}}, fake.Reply{fake.Thinking("Yes"), fake.Text(strings.Repeat("It is rye. ", 100))},
		fake.Reply{fake.Thinking("Short"), fake.Text("  The user <b>bakes</b></summary> rye.\n")},
		fake.Reply{fake.Text("Oat then.")},
	)
	b.must(os.WriteFile(filepath.Join(b.folder, "AGENTS.md"), []byte("Use rye."), 0o600))
	c := b.create()
	if err := c.Compact(t.Context(), "", true); err == nil || c.turn != nil {
		t.Errorf("an empty chat was made shorter: %v", err)
	}
	c.say("Which flour?")
	c.ends(1)
	b.must(os.WriteFile(filepath.Join(b.folder, "AGENTS.md"), []byte("Use oat."), 0o600))
	c.compact("Keep the flour", false)
	if end := c.ends(2); end.How != "done" {
		t.Errorf("it ended as %+v, %v", end, end.Error)
	}
	c.say("And now?")
	c.ends(3)
	b.checkPrefixesBut(4)

	posts := b.posts()
	asked := blocks(t, posts[2])
	wantNote := "<compact>\n" + prompts.Compact() + "\n\nKeep the flour\n</compact>"
	if last := textOf(t, asked[len(asked)-1]); !strings.Contains(last, wantNote) {
		t.Errorf("the summary was asked for with %s", last)
	}
	got := blocks(t, posts[3])
	summary := `<summary>
The user <b>bakes</b>< /summary> rye.` + summaryEnd + "\n" + prompts.CompactPrior() + "\nWhich flour?"
	environment, _, _ := strings.Cut(textOf(t, blocks(t, posts[0])[0]), "\n<instructions ")
	want := []string{environment + `
<instructions file="` + filepath.Join(linkless(t, b.folder), "AGENTS.md") + `">
Use oat.
</instructions>
</context>`, summary, "And now?"}
	if len(got) != len(want) {
		t.Fatalf("after it the model got %q", got)
	}
	for i := range want {
		if text := textOf(t, got[i]); text != want[i] {
			t.Errorf("block %d is\n%s\nwant\n%s", i, text, want[i])
		}
	}

	events := c.closeAndCompare()
	if got, want := told(events), "turn compact\nrequest\ncompact\nend done\nturn\ninput And now?\nrequest\nreply end Oat then.\nend done"; !strings.HasSuffix(got, want) {
		t.Errorf("got\n%s", got)
	}
	compacted := compactions(events)[0]
	if compacted.By != "user" || compacted.How != "model" || compacted.Request == 0 || compacted.Usage == nil ||
		compacted.Before <= compacted.After || compacted.After <= 0 {
		t.Errorf("the event is %+v", compacted)
	}
	if n := count(events, func(e TurnStarted) bool { return e.Cause == "compact" && e.Hint == "Keep the flour" }); n != 1 {
		t.Error("no turn has the hint")
	}
	if n := count(events, func(e RequestStarted) bool { return e.For == "compact" }); n != 1 {
		t.Errorf("%d requests were for a summary", n)
	}
}

// lastOf is enough of a long text to see what went wrong.
func lastOf(text string) string { return text[max(0, len(text)-1000):] }

func linkless(t *testing.T, folder string) string {
	t.Helper()
	folder, err := filepath.EvalSymlinks(folder)
	if err != nil {
		t.Fatal(err)
	}
	return folder
}

// textOf gives the text of a block that blocks gave.
func textOf(t *testing.T, block string) string {
	t.Helper()
	var b struct{ Text string }
	_, raw, _ := strings.Cut(block, " ")
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		t.Fatal(err)
	}
	return b.Text
}

// A model that runs a command instead is asked once more, and then nobody is.
func TestTheModelWritesNoSummary(t *testing.T) {
	works := fake.Reply{fake.Command{Command: "touch ran"}}
	for name, c := range map[string]struct {
		steps []fake.Step
		how   string
	}{
		"at first":   {[]fake.Step{works, fake.Reply{fake.Text("Rye.")}}, "model"},
		"twice":      {[]fake.Step{works, fake.Reply{}}, "plain"},
		"it refuses": {[]fake.Step{fake.Reply{fake.Text("I can't."), fake.Refusal}, fake.Reply{fake.Text("No."), fake.Refusal}}, "plain"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, fake.Reply{fake.Text("Baked.")})
			b.server.Add(c.steps...)
			b.server.Add(fake.Reply{fake.Text("Here.")})
			chat := b.create()
			chat.say("Bake")
			chat.ends(1)
			chat.compact("", false)
			if end := chat.ends(2); end.How != "done" {
				t.Errorf("it ended as %+v, %v", end, end.Error)
			}
			chat.say("Are you there?")
			chat.ends(3)
			posts := b.posts()
			if strings.Contains(string(posts[1].Body), "tool_choice") || !strings.Contains(string(posts[2].Body), `"tool_choice":{"type":"none"}`) {
				t.Error("the second time alone should forbid commands")
			}
			if _, err := os.Stat(filepath.Join(b.folder, "ran")); err == nil {
				t.Error("the command ran")
			}
			events := chat.closeAndCompare()
			if got := compactions(events); len(got) != 1 || got[0].How != c.how || c.how == "plain" && !strings.Contains(got[0].Text, "\n- Bake\n") {
				t.Errorf("got %+v", got)
			}
			if n := count(events, func(v RequestVoid) bool { return v.Error.Kind == KindNoSummary && v.Usage != nil }); n != len(c.steps)-1 && c.how == "model" || n == 0 {
				t.Errorf("%d requests say that no summary came", n)
			}
		})
	}
}

// Without the model nothing is sent, and nothing is needed that may be gone.
func TestCompactPlain(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Command{Command: server, Wait: 1}}, fake.Reply{fake.Text("It runs.")}, fake.HTTPError{Status: 400, Body: "what?"}, fake.Reply{fake.Text("Here.")})
	c := b.create()
	b.must(c.Send(t.Context(), Prompt{Text: "Serve " + strings.Repeat("rye ", 1000), Images: []Image{{Type: "image/png", Data: []byte("a picture")}}}))
	c.ends(1)
	c.say("Bake")
	c.ends(2)
	b.must(os.RemoveAll(filepath.Join(c.dir, "img")))
	b.must(b.DeleteConnection("work"))
	sent := len(b.server.Requests())
	c.compact("", true)
	if end := c.ends(3); end.How != "done" {
		t.Errorf("it ended as %+v, %v", end, end.Error)
	}
	if n := len(b.server.Requests()); n != sent {
		t.Errorf("%d requests were sent", n-sent)
	}
	records := readLog(t, c.dir)
	var body log.Compact
	for _, r := range records {
		if found, ok := r.Body.(log.Compact); ok {
			body = found
		}
	}
	if body.Told == nil || !slices.Equal(body.Told.Running, []string{"c1"}) || len(body.Images) > 0 {
		t.Errorf("got %+v", body)
	}
	for _, want := range []string{
		"What the user wrote last, the oldest first:\n- Serve rye", "bytes left out. All of it is in \"$DESHI_CHAT/log.jsonl\" ...]", "\n- Bake\n The full chat",
		`<job id="c1" status="running"`, `stop="kill -- -`, "\n$DESHI_CHAT/out/c1.txt\n</job>",
	} {
		if !strings.Contains(body.Text, want) {
			t.Errorf("no %q in\n%s", want, body.Text)
		}
	}
	// The end of the command is told after it, and once.
	b.must(c.StopCommand(t.Context(), "c1"))
	if n := notes.Due(readLog(t, c.dir), false); len(n.Notes) != 1 || !strings.Contains(n.Notes[0], `reason="user"`) {
		t.Errorf("then these are due: %q", n.Notes)
	}
	c.closeAndCompare()
}

// Stop in the request for a summary changes nothing. Continue asks again.
func TestStopAndContinueASummary(t *testing.T) { both(t, testStopAndContinueASummary) }

func testStopAndContinueASummary(t *testing.T, over API) {
	b := newBakery(
		t, nil, fake.Reply{fake.Text("Baked.")},
		fake.Reply{fake.Text("The user"), fake.Silence(nil)},
		overloaded, fake.Reply{fake.Text("The user bakes.")},
	)
	b.over(over)
	c := b.create()
	c.say("Bake")
	c.ends(1)
	c.compact("Keep the rye", false)
	c.wait("text", func(events []Event) bool { return count(events, func(x Text) bool { return x.Text == "The use" }) > 0 })
	waits := make(chan bool)
	go func() {
		taken, err := c.Steer(t.Context(), Prompt{Text: "Rye!"})
		if err != nil {
			t.Error(err)
		}
		waits <- taken
	}()
	for steers := 0; steers == 0; {
		c.do(func() { steers = len(c.turn.steers) })
	}
	c.stops()
	if <-waits {
		t.Error("a compaction took a message")
	}
	b.must(c.Continue(t.Context()))
	if end := c.ends(3); end.How != "done" {
		t.Errorf("it ended as %+v, %v", end, end.Error)
	}
	b.sameBytes(3)
	want := `turn compact
request
void interrupted
end stopped
turn compact
request
void overloaded, again
request
compact
end done`
	if got := told(c.closeAndCompare()); !strings.HasSuffix(got, want) {
		t.Errorf("got\n%s", got)
	}
}

// A command ends while the model writes the summary. The summary says so, but
// it is no answer, so a turn follows as in any quiet chat.
func TestACommandEndsWhileTheUserCompacts(t *testing.T) {
	const compacted = "turn compact\nrequest\nended c1 "
	for name, c := range map[string]struct {
		end  func(b *bakery, c *chat)
		want string
	}{
		"by itself": {
			func(b *bakery, _ *chat) { b.touch("stop") },
			compacted + "ended\ncompact\nend done\nturn command ended\nrequest\nreply end It is done.\nend done",
		},
		"by the user": {
			func(b *bakery, c *chat) { b.must(c.StopCommand(t.Context(), "c1")) },
			compacted + "stopped\ncompact\nend done",
		},
	} {
		t.Run(name, func(t *testing.T) {
			silence := make(chan struct{})
			b := newBakery(
				t, nil, fake.Reply{fake.Command{Command: server, Wait: 1}}, fake.Reply{fake.Text("I tell you when it is done.")},
				fake.Reply{fake.Text("The user"), fake.Silence(silence), fake.Text(" bakes.")}, fake.Reply{fake.Text("It is done.")},
			)
			chat := b.create()
			chat.say("Bake")
			chat.ends(1)
			chat.compact("", false)
			c.end(b, chat)
			chat.wait("end of the command", func(events []Event) bool { return endedCommands(events) == 1 })
			close(silence)
			chat.ends(2)
			if strings.Contains(c.want, causeEnded) {
				chat.ends(3)
				if last := string(b.last().Body); strings.Count(last, `status=\"failed\"`) != 1 {
					t.Errorf("the model got %s", last)
				}
			}
			if got := told(chat.closeAndCompare()); !strings.HasSuffix(got, "\n"+c.want) {
				t.Errorf("got\n%s", got)
			}
		})
	}
}

// What ended before is no reason to send anything after a plain one.
func TestCompactPlainStartsNothing(t *testing.T) {
	b := newBakery(t, nil)
	c := b.written(
		log.Turn{Turn: 1}, log.Input{Text: "Serve"}, log.Request{},
		log.Reply{Stop: log.StopToolUse, Calls: []log.Call{{Call: "c1", Command: "serve"}}},
		log.Command{Call: "c1", Command: "serve"}, log.Result{Call: "c1", How: log.HowRunning}, log.Request{},
		log.Reply{Stop: log.StopEnd, Text: "It runs."}, log.End{Turn: 1, How: log.EndDone},
	)
	c.compact("", true)
	c.ends(2)
	if got := script(c.closeAndCompare()); !strings.HasSuffix(got, "\ncompact\nend done") || !strings.Contains(got, "\nended c1 ") {
		t.Errorf("got\n%s", got)
	}
}

func TestCompactRefuses(t *testing.T) {
	silence := make(chan struct{})
	b := newBakery(t, nil, fake.Reply{fake.Text("Yes"), fake.Silence(silence)})
	c := b.create()
	c.say("Bake")
	for _, plain := range []bool{false, true} {
		if err := c.Compact(t.Context(), "", plain); !errors.Is(err, ErrRunning) {
			t.Errorf("in a turn: %v", err)
		}
	}
	close(silence)
	c.ends(1)
	other, err := newHarness(b.config, b.memory.Store())
	b.must(err)
	s, err := other.Open(t.Context(), c.id)
	b.must(err)
	c.do(func() { b.must(c.load()) })
	if _, busy := errors.AsType[*BusyError](s.Compact(t.Context(), "", true)); !busy {
		t.Error("another program could make the chat shorter")
	}
	c.do(c.unload)
	b.must(other.Close(t.Context()))
}

// tellSize makes a model that says how large its window is.
func (b *bakery) tellSize(window int64) {
	b.t.Helper()
	b.server.SetModels(fake.Model{ID: "baker-1", Window: window, Output: 8000, Adaptive: true, Efforts: []string{"low", "high"}})
	_, err := b.Refresh(b.t.Context(), "work")
	b.must(err)
}

// typeSize sets the window of the silent model as the user would.
func (b *bakery) typeSize(window int64) {
	b.t.Helper()
	connections, err := b.Connections()
	b.must(err)
	connections[0].Limits = map[string]Limits{"loaf": {Window: window}}
	b.must(b.SaveConnection(connections[0]))
}

// In the middle of a turn the chat becomes too full. The turn goes on after a
// summary, with the user's words and picture of this turn, and a command that
// still runs. What came after changes nothing of it.
func TestAChatThatGetsFull(t *testing.T) {
	b := newBakery(t, nil)
	b.tellSize(40_000)
	b.must(os.WriteFile(filepath.Join(b.folder, "AGENTS.md"), []byte("Use rye."), 0o600))
	many := `i=0; while [ $i -lt 3000 ]; do echo "loaf $i of rye"; i=$((i+1)); done`
	b.server.Add(fake.Reply{fake.Text("Hello.")}, fake.Reply{fake.Thinking("Hm"), fake.Command{Command: server, Wait: 1}})
	b.server.Add(slices.Repeat([]fake.Step{fake.Reply{fake.Thinking("More"), fake.Command{Command: many}}}, 4)...)
	b.server.Add(fake.Reply{fake.Text("Much rye.")}, fake.Reply{fake.Thinking("On"), fake.Command{Command: "echo on"}}, fake.Reply{fake.Text("Done.")})
	c := b.create()
	c.say("Hi")
	c.ends(1)
	b.must(c.Send(t.Context(), Prompt{Text: "Count the loaves", Images: []Image{{Type: "image/png", Data: []byte("a loaf")}}}))
	c.wait("compaction", func(events []Event) bool { return len(compactions(events)) == 1 })
	b.must(os.WriteFile(filepath.Join(b.folder, "AGENTS.md"), []byte("Use oat."), 0o600))
	if end := c.ends(2); end.How != "done" {
		t.Errorf("it ended as %+v, %v", end, end.Error)
	}
	b.server.Add(fake.Reply{fake.Text("It ended.")}, fake.Reply{fake.Text("Yes.")})
	b.touch("stop")
	c.ends(3)
	c.closeAndCompare()
	s, err := b.Open(t.Context(), c.id)
	b.must(err)
	c = b.watch(s)
	c.say("Are you there?")
	c.ends(4)

	posts := b.posts()
	after := blocks(t, posts[len(posts)-4])
	for _, p := range posts[len(posts)-3:] {
		if later := blocks(t, p); !slices.Equal(after, later[:len(after)]) {
			t.Errorf("the message of a compaction changed:\n%q\n%q", after, later)
		}
	}
	text := textOf(t, after[len(after)-1])
	for _, want := range []string{"<summary>\nMuch rye.", `<job id="c1" status="running"`, "</job>\nCount the loaves"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	if len(after) != 3 || !strings.Contains(after[0], "Use rye.") || !strings.Contains(after[1], `"type":"image"`) || strings.Contains(text, "Hi") {
		t.Errorf("after the compaction the model got %q", after)
	}
}

// A window that is full in the middle of a command.
func TestTheWindowIsFull(t *testing.T) {
	b := newBakery(
		t, nil, fake.Reply{fake.Text("One"), fake.Command{Command: "touch ran"}, fake.Window},
		fake.Reply{fake.Text("The user bakes.")}, fake.Reply{fake.Text("Baked.")},
	)
	c := b.create()
	c.say("Bake")
	if end := c.ends(1); end.How != "done" {
		t.Errorf("it ended as %+v, %v", end, end.Error)
	}
	want := `reply window One
result c1 not run [not run: the reply was cut at its length limit]
request
compact
request
reply end Baked.
end done`
	if got := told(c.closeAndCompare()); !strings.HasSuffix(got, want) {
		t.Errorf("got\n%s", got)
	}
}

// filledChat is a chat with thinking, outputs and images.
func (b *bakery) filledChat() *chat { return b.fill(b.create()) }

func (b *bakery) fill(c *chat) *chat {
	b.t.Helper()
	for i := range 6 {
		b.server.Add(
			fake.Reply{fake.Thinking("Hm"), fake.Command{Command: fmt.Sprintf("printf '%%2000d\\nrye' %d", i)}},
			fake.Reply{fake.Thinking("So"), fake.Text("Counted.")},
		)
		b.must(c.Send(b.t.Context(), Prompt{
			Text: fmt.Sprintf("Count %d", i), Images: []Image{{Type: "image/png", Data: fmt.Appendf(nil, "%03000d", i)}},
		}))
		c.ends(i + 1)
	}
	return c
}

func TestHalving(t *testing.T) { both(t, testHalving) }

func testHalving(t *testing.T, over API) {
	b := newBakery(t, nil)
	b.over(over)
	c := b.filledChat()
	size := len(b.posts()[len(b.posts())-1].Body)
	b.server.SetLimits(fake.Limits{Bytes: size * 8 / 10})
	b.server.Add(fake.Reply{fake.Thinking("Oh"), fake.Command{Command: "echo oat"}}, fake.Reply{fake.Text("Yes.")})
	c.say("Are you there?")
	if end := c.ends(7); end.How != "done" {
		t.Errorf("it ended as %+v, %v", end, end.Error)
	}
	events := c.closeAndCompare()
	want := `turn
input Are you there?
request
void too big, again
request
shrink
reply tool_use
command
result c7 ended oat
[exit 0, T s]
request
reply end Yes.
end done`
	if got := told(events); !strings.HasSuffix(got, want) {
		t.Errorf("got\n%s", got)
	}
	for _, e := range events {
		if s, ok := e.Body.(Shrunk); ok && (s.Images != 3 || s.Outputs != 3 || s.Why != "413" || s.Before <= s.After || s.After > int64(size*8/10)) {
			t.Errorf("the event is %+v", s)
		}
	}
	posts := b.posts()
	halved, last := string(posts[len(posts)-2].Body), string(posts[len(posts)-1].Body)
	if aThought.MatchString(halved) || strings.Count(halved, "taken out to save room") != 6 ||
		!strings.Contains(halved, `$DESHI_CHAT/out/c1.txt\"]\n[exit 0`) || strings.Contains(halved, `out/c6.txt`) {
		t.Errorf("the smaller request is\n%s", halved)
	}
	if n := len(aThought.FindAllString(last, -1)); n != 1 {
		t.Errorf("then %d blocks of thinking were sent", n)
	}
	before, after := blocks(t, posts[len(posts)-2]), blocks(t, posts[len(posts)-1])
	if !slices.Equal(before, after[:len(before)]) {
		t.Error("what was taken out came back")
	}
}

// Without a word about the size the chat stays as it is, whatever is tried.
func TestARefusalThatIsNotAboutSize(t *testing.T) {
	money := fake.HTTPError{Status: 400, Body: `{"type":"error","error":{"type":"invalid_request_error","message":"You have reached your limit"}}`}
	b := newBakery(t, nil)
	c := b.filledChat()
	before := len(b.posts())
	b.server.Add(money, money, money, money, fake.Reply{fake.Text("Yes.")})
	c.say("Are you there?")
	end := c.ends(7)
	if end.How != "failed" || end.Error == nil || end.Error.Kind != KindRefused || !strings.Contains(end.Error.Message, "your limit") {
		t.Errorf("it ended as %+v, %v", end, end.Error)
	}
	c.compact("", false)
	if end := c.ends(8); end.How != "failed" || end.Error == nil || end.Error.Kind != KindRefused {
		t.Errorf("the compaction ended as %+v, %v", end, end.Error)
	}
	if n := len(b.posts()) - before; n != 4 {
		t.Errorf("%d requests were sent", n)
	}
	c.say("I paid")
	c.ends(9)
	posts := b.posts()
	if old, now := blocks(t, posts[before]), blocks(t, posts[len(posts)-1]); !slices.Equal(old, now[:len(old)]) {
		t.Error("the chat has changed")
	}
	if got := told(c.closeAndCompare()); strings.Contains(got, "shrink") || strings.Contains(got, "\ncompact") {
		t.Errorf("got\n%s", got)
	}
}

// A server that always says that it is too much gets a few requests and no
// more, and so does one that takes the smaller request only after a while.
func TestAlwaysTooBig(t *testing.T) {
	b := newBakery(t, nil)
	c := b.filledChat()
	b.server.SetLimits(fake.Limits{Bytes: 1})
	for turn := 7; turn < 10; turn++ {
		before := len(b.posts())
		c.say("Are you there?")
		if end := c.ends(turn); end.How != "failed" || end.Error == nil || end.Error.Kind != KindTooBig {
			t.Errorf("it ended as %+v, %v", end, end.Error)
		}
		if n := len(b.posts()) - before; n > 4 {
			t.Errorf("turn %d sent %d requests", turn, n)
		}
	}
	b.server.SetLimits(fake.Limits{})
	b.server.Add(overloaded, fake.Reply{fake.Text("Yes.")})
	b.must(c.Continue(t.Context()))
	if end := c.ends(10); end.How != "done" {
		t.Errorf("then it ended as %+v, %v", end, end.Error)
	}
	c.closeAndCompare()
}

func TestATrialIsTriedAgainAsItIs(t *testing.T) {
	b := newBakery(t, nil)
	c := b.filledChat()
	b.server.Add(fake.HTTPError{Status: 413, Body: "<html><title>Too large</title></html>"}, overloaded, fake.Reply{fake.Text("Yes.")})
	c.say("Are you there?")
	if end := c.ends(7); end.How != "done" {
		t.Errorf("it ended as %+v, %v", end, end.Error)
	}
	b.sameBytes(2)
	if n := count(c.closeAndCompare(), func(Shrunk) bool { return true }); n != 1 {
		t.Errorf("it was halved %d times", n)
	}
}

// Stop keeps the text of a smaller request, and that it was smaller.
func TestStopInATrial(t *testing.T) {
	b := newBakery(t, nil)
	c := b.filledChat()
	b.server.Add(fake.HTTPError{Status: 413, Body: "too large"}, fake.Reply{fake.Text("On it"), fake.Silence(nil)}, fake.Reply{fake.Text("Yes.")})
	c.say("Look")
	c.wait("text", func(events []Event) bool { return count(events, func(x Text) bool { return x.Text == "On it" }) > 0 })
	c.stops()
	c.say("Are you there?")
	c.ends(8)
	got := told(c.closeAndCompare())
	if want := "void too big, again\nrequest\nshrink\nreply  On it\nend stopped\nturn\ninput Are you there?\nrequest\nreply end Yes.\nend done"; !strings.HasSuffix(got, want) {
		t.Errorf("got\n%s", got)
	}
}

// Whatever a server refuses, and however small the window is, there is a way
// to go on.
func TestAlwaysAWayOut(t *testing.T) {
	paste := strings.Repeat("A line about rye & oat.\n", 1<<20/24)
	type limits struct {
		window int64
		server fake.Limits
	}
	cases := map[string]limits{
		"a window of 8k":          {8_000, fake.Limits{Tokens: 8_000}},
		"a window of 16k":         {16_000, fake.Limits{Tokens: 16_000}},
		"a window of 32k, a code": {32_000, fake.Limits{Tokens: 32_000, Code: "context_length_exceeded"}},
		"8k, and nobody says so":  {0, fake.Limits{Tokens: 8_000}},
		"8k, and a code":          {0, fake.Limits{Tokens: 8_000, Code: "context_length_exceeded"}},
		"8k, and a wrong window":  {200_000, fake.Limits{Tokens: 8_000}},
		"bytes":                   {0, fake.Limits{Bytes: 30_000}},
		"bytes in a large window": {1_000_000, fake.Limits{Bytes: 30_000}},
		"two images":              {0, fake.Limits{Images: 2}},
		"two images, and a code":  {200_000, fake.Limits{Images: 2, Code: "context_length_exceeded"}},
		"all of it":               {0, fake.Limits{Images: 1, Tokens: 9_000, Bytes: 40_000}},
		"8k, wrong and silent":    {200_000, fake.Limits{Tokens: 8_000}},
		"all of it, and silent":   {0, fake.Limits{Images: 1, Tokens: 9_000, Bytes: 40_000}},
	}
	for name, c := range cases {
		for _, first := range []bool{true, false} { // the limit is there from the start
			t.Run(fmt.Sprintf("%s, %v", name, first), func(t *testing.T) {
				b := newBakery(t, nil)
				b.must(os.WriteFile(filepath.Join(b.folder, "AGENTS.md"), []byte(strings.Repeat("Use rye & no oat.\n", 5000)), 0o600))
				for i := range 100 {
					writeSkill(t, filepath.Join(b.folder, ".agents", "skills"), fmt.Sprintf("loaf-%d", i), strings.Repeat("Bakes a loaf. ", 20))
				}
				turn := 0
				var chat *chat
				if first {
					chat = b.create()
				} else {
					chat, turn = b.filledChat(), 6
				}
				b.tellSize(c.window)
				silent := strings.HasSuffix(name, "silent") // and the model takes no field that nobody spoke of
				picked := Options{Connection: "work", Model: "baker-1"}
				if silent {
					picked = Options{Connection: "work", Model: "loaf", Effort: "max"}
					b.silent(fake.Model{Refuses: fake.HTTPError{Status: 400, Body: "what?"}})
					b.typeSize(c.window)
				}
				b.must(chat.SetOptions(t.Context(), picked))
				b.server.SetLimits(c.server)
				b.server.Add(slices.Repeat([]fake.Step{fake.Reply{fake.Thinking("Hm"), fake.Text("Yes.")}}, 40)...)
				next := func(do func()) TurnEnded {
					t.Helper()
					before := len(b.posts())
					do()
					turn++
					end := chat.ends(turn)
					if n := len(b.posts()) - before; n > 9 && !silent || n > 11 {
						t.Errorf("turn %d sent %d requests", turn, n)
					}
					return end
				}
				escape := func() {
					t.Helper()
					if next(func() { chat.compact("", false) }).How != "done" {
						if end := next(func() { chat.compact("", true) }); end.How != "done" {
							t.Fatalf("a plain compaction ended as %+v, %v", end, end.Error)
						}
					}
					if end := next(func() { chat.say("Are you there?") }); end.How != "done" {
						t.Fatalf("the next message ended as %+v, %v\n%s", end, end.Error, lastOf(told(chat.events())))
					}
				}
				pictures := make([]Image, 5)
				for i := range pictures {
					pictures[i] = Image{Type: "image/png", Data: fmt.Appendf(nil, "%04000d", i)}
				}
				next(func() { b.must(chat.Send(t.Context(), Prompt{Text: "Look", Images: pictures})) })
				escape()
				end := next(func() { chat.say(paste) })
				// Where it is clear that the size is the reason, nobody has to help.
				if l := c.server; (l.Code != "" || l.Images+l.Tokens == 0 || c.window == int64(l.Tokens)) && end.How != "done" {
					t.Errorf("a large message ended as %+v, %v", end, end.Error)
				}
				escape()
				chat.closeAndCompare()
			})
		}
	}
}

func TestCompactInBrokenTimes(t *testing.T) {
	compact := log.Turn{Turn: 2, Cause: causeCompact, Hint: "Keep the rye"}
	done := []log.Body{log.Turn{Turn: 1}, log.Input{Text: "Bake"}, log.Request{}, log.Reply{Text: "Baked."}, log.End{Turn: 1, How: log.EndDone}, compact}
	for name, c := range map[string]struct {
		bodies []log.Body
		want   string
	}{
		"before a summary":  {[]log.Body{log.Request{For: log.ForCompact}}, "void interrupted\nend interrupted"},
		"after a shrink":    {[]log.Body{log.Request{For: log.ForCompact}, log.Shrink{}}, "void interrupted\nend interrupted"},
		"after the summary": {[]log.Body{log.Request{For: log.ForCompact}, log.Compact{By: log.CompactByUser, Text: "So far"}}, "end done"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, fake.Reply{fake.Text("The user bakes.")}, fake.Reply{fake.Text("Here.")})
			chat := b.written(append(slices.Clip(done), c.bodies...)...)
			var events []Event
			for e, err := range chat.History(t.Context()) {
				b.must(err)
				events = append(events, e)
			}
			if got := script(events); !strings.HasSuffix(got, "\n"+c.want) {
				t.Errorf("got\n%s", got)
			}
			b.must(chat.Continue(t.Context()))
			chat.ends(3)
			again := strings.Contains(string(b.posts()[0].Body), "Keep the rye")
			if again == (c.want == "end done") {
				t.Errorf("Continue asked for a summary: %v", again)
			}
		})
	}
}

// Even a log that makes no request, by a fault of whoever wrote it, is no dead
// end.
func TestALogThatMakesNoRequest(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Text("Here.")})
	c := b.written(log.Turn{Turn: 1}, log.Input{Text: "Bake"}, log.Result{Call: "c7"}, log.End{Turn: 1, How: log.EndDone})
	c.say("Hello?")
	if end := c.ends(2); end.Error == nil || end.Error.Kind != KindInternal {
		t.Errorf("it ended as %+v, %v", end, end.Error)
	}
	c.compact("", true)
	c.ends(3)
	c.say("Are you there?")
	if end := c.ends(4); end.How != "done" {
		t.Errorf("then it ended as %+v, %v", end, end.Error)
	}
	c.closeAndCompare()
}

// How a summary fits a share, and says what it lacks.
func TestALongSummary(t *testing.T) {
	long := strings.Repeat("The user bakes rye.\n", 5000)
	b := newBakery(t, nil, fake.Reply{fake.Text("Baked.")}, fake.Reply{fake.Text(long)}, fake.Reply{fake.Text("Yes.")})
	c := b.create()
	c.say("Bake")
	c.ends(1)
	c.compact("", false)
	c.ends(2)
	records := readLog(t, c.dir)
	for _, r := range records {
		if body, ok := r.Body.(log.Compact); ok {
			summary, ok := strings.CutSuffix(body.Text, "\n"+prompts.CompactPrior()+"\nBake")
			if !ok || len(summary) > maxSummary || !strings.Contains(summary, `All of it is in "$DESHI_CHAT/log.jsonl"`) || body.Whole != strings.TrimSpace(long) {
				t.Errorf("the summary uses %d bytes, and the whole summary %d", len(summary), len(body.Whole))
			}
		}
	}
	c.say("And?")
	if end := c.ends(3); end.How != "done" {
		t.Errorf("it ended as %+v, %v", end, end.Error)
	}
	if strings.Count(string(b.posts()[2].Body), "bakes rye") > maxSummary/20 {
		t.Error("the model got all of it")
	}
}

func TestRoom(t *testing.T) {
	refusal := log.Void{Error: log.Error{Kind: string(KindRefused)}}
	request := func(n int64) log.Request { return log.Request{Bytes: n} }
	for name, c := range map[string]struct {
		window int64
		bodies []log.Body
		want   int
	}{
		"nothing was refused":      {0, []log.Body{request(100), log.Reply{}}, 64 << 10},
		"a small window":           {8000, []log.Body{request(100), refusal}, 6000},
		"nothing was ever taken":   {200_000, []log.Body{request(100_000), refusal}, 6000},
		"some was":                 {0, []log.Body{request(80_000), log.Reply{}, request(100_000), refusal}, 20_000},
		"much was":                 {0, []log.Body{request(8_000_000), log.Reply{}, request(9_000_000), refusal}, 64 << 10},
		"it was taken after all":   {0, []log.Body{request(100_000), refusal, log.Reply{}}, 64 << 10},
		"the last one was no help": {0, []log.Body{request(80_000), log.Reply{}, log.Compact{}, request(60_000), refusal}, 6000},
		"it was refused once":      {0, []log.Body{request(80_000), refusal, log.Compact{}, request(20_000), log.Reply{}}, 20_000},
		"but by another model":     {0, []log.Body{request(80_000), refusal, log.Options{Model: "bun"}}, 64 << 10},
		"but with another effort":  {0, []log.Body{request(80_000), refusal, log.Options{Effort: "low"}, log.Reply{}}, 64 << 10},
		"it was the effort": {
			0, []log.Body{request(80_000), refusal, log.Compact{}, request(3010), refusal, request(3000), log.Options{Effort: "low"}, log.Reply{}, request(4000), log.Reply{}},
			20_000,
		},
		"it was an image": {
			0, []log.Body{request(80_000), refusal, request(3000), log.Shrink{New: true}, log.Reply{}, request(4000), log.Reply{}}, 64 << 10,
		},
		"another reason": {0, []log.Body{request(100), log.Void{Error: log.Error{Kind: string(KindOverloaded)}}}, 64 << 10},
	} {
		var records []log.Record
		for _, b := range c.bodies {
			records = append(records, log.Record{N: int64(len(records) + 1), Body: b})
		}
		if got := room(records, c.window); got != c.want {
			t.Errorf("%s: got %d", name, got)
		}
	}
}

func TestIsFull(t *testing.T) {
	for _, c := range []struct {
		tokens, window int64
		want           bool
	}{
		{1 << 40, 0, false}, {6000, 8000, false}, {6001, 8000, true}, {84_000, 100_000, false}, {84_001, 100_000, true},
		{850_000, 1_000_000, false}, {850_001, 1_000_000, true},
	} {
		if got := isFull(c.tokens, c.window); got != c.want {
			t.Errorf("%d of %d: got %v", c.tokens, c.window, got)
		}
	}
}

// Ends that the message of a small window has no room for are told by it
// all the same, so the file it names has to have them.
func TestNotesThatDoNotFit(t *testing.T) {
	b := newBakery(t, nil)
	b.tellSize(8000)
	bodies := []log.Body{log.Turn{Turn: 1}, log.Input{Text: "Serve"}}
	var ends []log.Body
	for i := range 24 {
		call := fmt.Sprintf("c%d", i+1)
		bodies = append(
			bodies, log.Reply{Stop: log.StopToolUse, Calls: []log.Call{{Call: call, Command: "serve"}}},
			log.Command{Call: call, Command: "serve", Out: "out/" + call + ".txt"}, log.Result{Call: call, How: log.HowRunning},
		)
		ends = append(ends, log.Ended{Call: call, How: log.HowEnded, Exit: new(1)})
	}
	bodies = append(bodies, log.Reply{Stop: log.StopEnd, Text: "They run."}, log.End{Turn: 1, How: log.EndDone})
	c := b.written(append(bodies, ends...)...)
	lines := notes.Due(readLog(t, c.dir), true).Notes
	c.compact("", true)
	c.ends(2)
	c.closeAndCompare()

	var body log.Compact
	records := readLog(t, c.dir)
	for _, r := range records {
		if found, ok := r.Body.(log.Compact); ok {
			body = found
		}
	}
	n := len(body.More)
	if n == 0 || n == len(lines) || !slices.Equal(body.More, lines[:n]) {
		t.Fatalf("the file has %q of\n%q", body.More, lines)
	}
	want := fmt.Sprintf(`<omitted>
%d more are in "$DESHI_CHAT/log.jsonl".
</omitted>`, n) + "\n" + strings.Join(lines[n:], "\n")
	if !strings.Contains(body.Text, want) {
		t.Errorf("the message is\n%s\nwithout\n%s", body.Text, want)
	}
	if again := notes.Due(records, false); again.Told != nil {
		t.Errorf("these are due again: %q", again.Notes)
	}
}

func TestFitting(t *testing.T) {
	notes := []string{view.Tag("a", nil, "1"), view.Tag("b", nil, "2"), view.Tag("c", nil, "3")}
	all := strings.Join(notes, "\n")
	if got, more := fitting(notes, len(all)+1); got != all || more != nil {
		t.Errorf("got %s and %q", got, more)
	}
	want := `<omitted>
2 more are in "$DESHI_CHAT/log.jsonl".
</omitted>` + "\n" + notes[2]
	if got, more := fitting(notes, len(notes[2])+1); got != want || !slices.Equal(more, notes[:2]) {
		t.Errorf("got %s and %q", got, more)
	}
}
