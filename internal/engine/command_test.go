package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// server is a command that goes on until there is a file "stop". Like all
// loops here it ends by itself after a minute: a test that is killed can't
// end it.
const server = "echo ready; until [ -e stop ] || [ $SECONDS -gt 60 ]; do sleep 0.02; done; exit 1"

var (
	numbers   = regexp.MustCompile(`(process |pid="|-- -|after )\d+`)
	jobTiming = regexp.MustCompile(`time="\d{2}:\d{2}:\d{2}\.\d{3}" duration="\d+\.\d{3}s"`)
)

// told is the script without process ids and times.
func told(events []Event) string {
	return numbers.ReplaceAllString(took.ReplaceAllString(jobTiming.ReplaceAllString(script(events), "TIMING"), "T s"), "${1}N")
}

func (b *bakery) touch(name string) {
	b.t.Helper()
	b.must(os.WriteFile(filepath.Join(b.folder, name), nil, 0o600))
}

func endedCommands(events []Event) int { return count[CommandEnded](events, nil) }

func TestACommandIsHandedOver(t *testing.T) {
	b := newBakery(
		t, nil,
		fake.Reply{fake.Command{Command: server, Wait: 1}, fake.Command{Command: "echo never"}},
		fake.Reply{fake.Text("It runs.")},
		fake.Reply{fake.Text("It crashed.")},
	)
	c := b.create()
	c.say("Start the server")
	c.ends(1)
	running := c.Running()
	if len(running) != 1 || running[0].Call != "c1" || running[0].Command != server || running[0].PID == 0 {
		t.Fatalf("running is %+v", running)
	}
	c.wait("output", func(events []Event) bool { return count[Output](events, nil) > 0 })
	if out, err := os.ReadFile(running[0].Output); err != nil || string(out) != "ready\n" {
		t.Errorf("its output is %q, %v", out, err)
	}
	b.touch("stop")
	if end := c.ends(2); end.How != "done" {
		t.Errorf("the harness's own turn ended as %+v", end)
	}
	if len(c.Running()) != 0 {
		t.Errorf("running is %+v", c.Running())
	}
	want := `started
options
turn
input Start the server
request
reply tool_use
command
result c1 running ready
<job id="c1" status="running" pid="N" stop="kill -- -N">
$DESHI_CHAT/out/c1.txt
</job>
result c2 not run [not run: the command before it is still running]
request
reply end It runs.
end done
ended c1 ended
turn command ended
input <job id="c1" status="failed" exit="1" TIMING>
$DESHI_CHAT/out/c1.txt
</job>|
request
reply end It crashed.
end done`
	got := told(c.closeAndCompare())
	got = strings.Replace(got, "running <job", "running ready\n<job", 1) // bash may take a second to start
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	b.checkPrefixes()
	if live := count(c.events(), func(o Output) bool { return o.Call == "c1" && string(o.Data) == "ready\n" }); live != 1 {
		t.Errorf("the output came %d times", live)
	}
}

func TestACommandEndsWhileATurnRuns(t *testing.T) {
	b := newBakery(
		t, nil,
		fake.Reply{fake.Command{Command: server, Wait: 1}},
		fake.Reply{fake.Command{Command: `touch stop; until grep -q '"k":"ended"' "$DESHI_CHAT/log.jsonl" || [ $SECONDS -gt 60 ]; do sleep 0.02; done`}},
		fake.Reply{fake.Text("It ended.")},
		fake.Reply{fake.Text("Bye.")},
	)
	c := b.create()
	c.say("Start and stop the server")
	c.ends(1)
	c.say("Thanks")
	c.ends(2)
	events := c.closeAndCompare()
	if got := told(events); strings.Count(got, `<job id="c1" status="failed"`) != 1 || strings.Contains(got, "turn command ended") {
		t.Errorf("the end should be told once, in the turn:\n%s", got)
	}
	if last := string(b.posts()[2].Body); !strings.Contains(last, `status=\"failed\" exit=\"1\"`) {
		t.Errorf("the third request is %s", last)
	}
	b.checkPrefixes()
}

func TestAStoppedCommandStartsNoTurn(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Command{Command: server, Wait: 1}}, fake.Reply{fake.Text("It runs.")}, fake.Reply{fake.Text("I know.")})
	c := b.create()
	c.say("Start the server")
	c.ends(1)
	b.must(c.StopCommand(t.Context(), "c1"))
	if len(c.Running()) != 0 {
		t.Errorf("running is %+v", c.Running())
	}
	b.must(c.StopCommand(t.Context(), "c1")) // it has ended already
	c.say("I stopped it")
	c.ends(2)
	got := told(c.closeAndCompare())
	if !strings.Contains(got, "ended c1 stopped\nturn\ninput <job") || !strings.Contains(got, `status="stopped" TIMING reason="user"`) {
		t.Errorf("got\n%s", got)
	}
}

func TestTheCommandInFrontCanBeStopped(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Command{Command: server}, fake.Command{Command: "echo next"}}, fake.Reply{fake.Text("Well.")})
	c := b.create()
	c.say("Start the server")
	c.wait("command", func(events []Event) bool { return count[Output](events, nil) > 0 })
	b.must(c.StopCommand(t.Context(), "c1"))
	c.ends(1)
	got := told(c.closeAndCompare())
	if !strings.Contains(got, "result c1 stopped ready\n[stopped by the user after N s]\ncommand\nresult c2 ended next") {
		t.Errorf("got\n%s", got)
	}
}

func TestWhatACommandLeavesBehind(t *testing.T) {
	b := newBakery(
		t, nil,
		fake.Reply{fake.Command{Command: "(until [ -e stop ] || [ $SECONDS -gt 60 ]; do sleep 0.02; done) & echo started"}},
		fake.Reply{fake.Text("It runs.")}, fake.Reply{fake.Text("Hm.")},
	)
	c := b.create()
	c.say("Start it")
	c.ends(1)
	if running := c.Running(); len(running) != 1 {
		t.Errorf("running is %+v", running)
	}
	b.touch("stop")
	c.wait("end of c1", func(events []Event) bool { return endedCommands(events) == 1 })
	if running := c.Running(); len(running) != 0 {
		t.Errorf("running is %+v", running)
	}
	c.say("And now?")
	c.ends(2)
	got := told(c.closeAndCompare())
	if !strings.Contains(got, "It left processes running. To stop them: kill -- -N]") || strings.Contains(got, "<job") {
		t.Errorf("got\n%s", got)
	}
}

// A shell in the background ends before a program that it started.
func TestABackgroundCommandLeavesSomethingBehind(t *testing.T) {
	b := newBakery(
		t, nil,
		fake.Reply{fake.Command{Command: "(until [ -e over ] || [ $SECONDS -gt 60 ]; do sleep 0.02; done) & " + server, Wait: 1}},
		fake.Reply{fake.Text("It runs.")}, fake.Reply{fake.Text("Something is left.")},
	)
	c := b.create()
	c.say("Start both")
	c.ends(1)
	b.touch("stop")
	c.ends(2)
	if len(c.Running()) != 1 {
		t.Errorf("running is %+v", c.Running())
	}
	b.touch("over")
	c.wait("second end of c1", func(events []Event) bool { return endedCommands(events) == 2 })
	got := told(c.closeAndCompare())
	if strings.Count(got, `status="failed"`) != 1 || !strings.Contains(got, `exit="1" TIMING processes="running"`) {
		t.Errorf("got\n%s", got)
	}
}

func TestNoTurnStartsAfterAFailedOne(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Command{Command: server, Wait: 1}}, fake.HTTPError{Status: 402, Body: "oh"}, fake.Reply{fake.Text("Yes.")})
	c := b.create()
	c.say("Start the server")
	if end := c.ends(1); end.How != "failed" {
		t.Errorf("it ended as %+v", end)
	}
	b.touch("stop")
	c.wait("end of c1", func(events []Event) bool { return endedCommands(events) == 1 })
	c.say("Are you there?")
	c.ends(2)
	if got := told(c.closeAndCompare()); !strings.Contains(got, "ended c1 ended\nturn\ninput <job") {
		t.Errorf("got\n%s", got)
	}
}

func TestCloseEndsWhatRuns(t *testing.T) {
	b := newBakery(
		t, nil,
		fake.Reply{fake.Command{Command: server, Wait: 1}},
		fake.Reply{fake.Command{Command: server}, fake.Command{Command: "echo never"}},
		fake.Reply{fake.Text("Welcome"), fake.Text(" back."), fake.Silence(nil)},
	)
	c := b.create()
	c.say("Start two servers")
	c.wait("second server", func(events []Event) bool { return count(events, func(o Output) bool { return o.Call == "c2" }) > 0 })
	got := told(c.closeAndCompare())
	for _, want := range []string{
		"result c2 stopped ready\n[stopped after N s: the program was closed]\nresult c3 not run [not run: the program was closed]\nend interrupted",
		"ended c1 stopped",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}

	s, err := b.Open(t.Context(), c.Info().ID)
	b.must(err)
	c = b.watch(s)
	c.say("Go on")
	c.wait("text", func(events []Event) bool {
		return count(events, func(x Text) bool { return strings.Contains(x.Text, "back.") }) > 0
	})
	if got := told(c.closeAndCompare()); !strings.HasSuffix(got, "reply  Welcome\n\n back.\nend interrupted") {
		t.Errorf("got\n%s", got)
	}
}

func TestMayWake(t *testing.T) {
	var records []log.Record
	add := func(bodies ...log.Body) {
		for _, b := range bodies {
			records = append(records, log.Record{N: int64(len(records) + 1), Body: b})
		}
	}
	is := func(when string, want bool) {
		t.Helper()
		if got := mayWake(records); got != want {
			t.Errorf("%s: %v", when, got)
		}
	}
	add(log.Session{})
	is("a new chat", false)
	for _, how := range []string{log.EndStopped, log.EndRefused, log.EndLength, log.EndInterrupted, log.EndFailed} {
		add(log.Turn{}, log.End{How: how})
		is("after "+how, false)
	}
	add(log.Turn{})
	is("in a turn", false)
	add(log.End{How: log.EndDone})
	is("after done", true)
	for range maxOwnTurns - 1 {
		add(log.Turn{Cause: causeEnded}, log.End{How: log.EndDone})
	}
	is("after 19 of its own", true)
	add(log.Turn{Cause: causeEnded}, log.End{How: log.EndDone})
	is("after 20", false)
	add(log.Turn{Cause: "alarm"}, log.End{How: log.EndDone})
	is("after one of the host's", false)
	add(log.Turn{}, log.End{How: log.EndDone})
	is("after the user's", true)
	add(log.Turn{Cause: causeCompact}, log.End{How: log.EndDone})
	is("after it was made shorter", true)
	add(log.Turn{Cause: causeCompact}, log.End{How: log.EndStopped})
	is("after that was stopped", false)
	add(log.Turn{Cause: causeCompact}, log.End{How: log.EndDone})
	is("after it was made shorter then", false)
	add(log.Turn{}, log.End{How: log.EndDone})
	is("after the user's again", true)
	add(log.Rewind{To: int64(len(records))})
	is("after a rewind", false)
}

// A command ends in the moment in which the user writes. Whoever is first,
// each message is in the chat once, and so is each end.
func TestAnEndAndAMessageAtOnce(t *testing.T) {
	const chats, rounds = 4, 10 // each round waits for the disk several times
	var all sync.WaitGroup
	for range chats {
		b := newBakery(t, nil)
		for range 3 * rounds {
			b.server.Add(fake.Reply{fake.Text("Yes.")})
		}
		c := b.create()
		all.Go(func() {
			for i := 1; i <= rounds; i++ {
				endAndSay(c, i)
			}
			got := script(c.closeAndCompare())
			for i := 1; i <= rounds; i++ {
				message, end := strings.Count(got, fmt.Sprintf("message %d.", i)), strings.Count(got, fmt.Sprintf(`<job id="s%d"`, i))
				if message != 1 || end != 1 {
					t.Errorf("message %d is there %d times and the end of its command %d times", i, message, end)
				}
			}
			b.checkPrefixes()
		})
	}
	all.Wait()
}

func endAndSay(c *chat, i int) {
	t := c.b.t
	call := fmt.Sprintf("s%d", i)
	// A turn that left a command running, without the second it would take.
	for ran := false; !ran; {
		c.do(func() {
			if c.turn != nil {
				return
			}
			ran = true
			if err := c.load(); err != nil {
				t.Error(err)
				return
			}
			defer c.unload()
			_, o, _ := view.Picked(c.records)
			by := log.By{o.API, o.URL, o.Model}
			raw := fmt.Sprintf(`[{"type":"tool_use","id":%q,"name":"bash","input":{"command":"serve"}}]`, call)
			for _, b := range []log.Body{
				log.Input{Text: "Serve"},
				log.Reply{By: by, Stop: log.StopToolUse, Calls: []log.Call{{Call: call, ID: call, Command: "serve"}}, Raw: []byte(raw)},
				log.Command{Call: call, Command: "serve"}, log.Result{Call: call, How: log.HowRunning, Text: "[still running]"},
				log.Reply{By: by, Stop: log.StopEnd, Text: "It runs.", Raw: []byte(`[{"type":"text","text":"It runs."}]`)}, log.End{How: log.EndDone},
			} {
				if err := c.add(b); err != nil {
					t.Error(err)
				}
			}
			c.commands = []*command{{}} // so the lock is held
		})
	}
	var both sync.WaitGroup
	both.Go(func() { c.do(func() { c.commands = nil; c.logEnd(log.Ended{Call: call, How: log.HowEnded}) }) })
	both.Go(func() {
		for {
			err := c.Send(t.Context(), Prompt{Text: fmt.Sprintf("message %d.", i)})
			if !errors.Is(err, ErrRunning) {
				if err != nil {
					t.Error(err)
				}
				return
			}
			time.Sleep(time.Millisecond) // a turn takes about that long
		}
	})
	both.Wait()
	// The next round needs a quiet chat, with nothing left to tell.
	c.wait("quiet chat", func([]Event) bool {
		quiet := false
		c.do(func() { quiet = c.turn == nil })
		return quiet
	})
}
