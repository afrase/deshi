package engine

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/keys"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/notes"
	"github.com/afrase/deshi/internal/shell"
	"github.com/afrase/deshi/internal/view"
)

// written makes a chat whose log goes on with these records and then stops,
// as after a crash, and opens it.
func (b *bakery) written(bodies ...log.Body) *chat {
	b.t.Helper()
	c := b.create()
	b.must(c.Close(b.t.Context()))
	records := readLog(b.t, c.dir)
	first := records[0].Body.(log.Session)
	l, _, err := log.Create(b.sessions(), first)
	b.must(err)
	for _, body := range append([]log.Body{records[1].Body}, bodies...) {
		_, err := l.Append(body)
		b.must(err)
	}
	b.must(l.Close())
	b.must(os.RemoveAll(c.dir))
	s, err := b.Open(b.t.Context(), filepath.Base(l.Dir()))
	b.must(err)
	return b.watch(s)
}

// A call to a tool server that was cut off may have been done, and one that
// the server was not asked for was not. There is no process to look for.
func TestTheBooksOfCallsToServers(t *testing.T) {
	calls := []log.Call{
		{Call: "c1", ID: "t1", Tool: "mcp", Input: []byte(`{"server":"oven","tool":"bake","arguments":{}}`)},
		{Call: "c2", ID: "t2", Tool: "mcp", Input: []byte(`{"server":"oven"}`)},
		{Call: "c3", ID: "t3", Command: "touch ran"},
	}
	made := []log.Call{{Call: "c1", ID: "t1", Tool: "show", Input: []byte(`{"command":"touch ran"}`)}, calls[1], calls[2]}
	made[1].Bad, made[1].Input = "[", nil
	asked := log.Command{Call: "c1", Server: "oven", Tool: "bake", Out: "out/c1.txt"}
	const closed = "not run [not run: the program was closed]\n"
	const behind = "not run [not run: the call before it is a question to the user]\n"
	for name, c := range map[string]struct {
		calls  []log.Call
		bodies []log.Body
		want   string
	}{
		"before the server was asked": {calls, nil, "result c1 " + closed + "result c2 " + closed + "result c3 " + closed},
		"and a second crash in here":  {calls, []log.Body{log.Result{Call: "c1", How: log.HowNotRun, Text: "[not run: the program was closed]"}}, "result c2 " + closed + "result c3 " + closed},
		"after it was asked":          {calls, []log.Body{asked}, "result c1 unknown " + shell.CutOff + "\nresult c2 " + closed + "result c3 " + closed},
		"after it had answered":       {calls, []log.Body{asked, log.Result{Call: "c1", How: log.HowEnded, Text: "[done]"}}, "result c2 " + closed + "result c3 " + closed},
		"after nobody could say what became of one": {
			[]log.Call{calls[0], calls[2]}, []log.Body{asked, log.Result{Call: "c1", How: log.HowUnknown, Text: "[broke off]"}}, "result c3 " + closed,
		},
		"behind a question": {
			calls, []log.Body{asked, log.Result{Call: "c1", How: log.HowEnded, Text: "No.", Asks: true}}, "result c2 " + behind + "result c3 " + behind,
		},
		"and a second crash there": {
			calls, []log.Body{asked, log.Result{Call: "c1", How: log.HowEnded, Text: "No.", Asks: true}, log.Result{Call: "c2", How: log.HowNotRun}}, "result c3 " + behind,
		},
		"after the last one": {
			calls[:1], []log.Body{asked, log.Result{Call: "c1", How: log.HowEnded, Text: "[done]", Images: []log.Image{{File: "img/a.png", Type: "image/png"}}}}, "",
		},
		"what can't run is no call that ran": {
			made, nil, "result c1 not run [not run: there is no tool \"show\". For a server's tool call mcp]\nresult c2 not run [not run: the arguments were not valid JSON: []\n" +
				"result c3 " + closed,
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, fake.Reply{fake.Text("Here.")})
			reply := log.Reply{Stop: log.StopToolUse, Text: "Yes.", Calls: c.calls}
			chat := b.written(append([]log.Body{log.Turn{Turn: 1}, log.Input{Text: "Bake"}, log.Request{For: log.ForTurn}, reply}, c.bodies...)...)
			b.must(os.WriteFile(filepath.Join(chat.dir, "img", "a.png"), []byte("a loaf"), 0o600))
			if got := script(chat.history()); !strings.HasSuffix(got, "\n"+c.want+"end interrupted") || strings.Contains(got, "ended c1") {
				t.Errorf("got\n%s", got)
			}
			chat.say("Are you there?")
			if end := chat.ends(2); end.How != "done" {
				t.Errorf("the next turn ended as %+v, %v", end, end.Error)
			}
			// A fork has the calls, their files and all tools.
			b.must(os.WriteFile(filepath.Join(chat.dir, "out", "c1.txt"), []byte("baked"), 0o600))
			fork := chat.fork(0, "")
			b.server.Add(fake.Reply{fake.Text("Yes.")}, fake.Reply{fake.Text("Yes.")})
			chat.asks("And now?")
			fork.asks("And now?")
			posts := b.posts()
			if !bytes.Equal(posts[1].Body, posts[2].Body) || strings.Count(string(posts[1].Body), `"name":"mcp"`) < 1 {
				t.Errorf("the chat sent\n%s\nand the fork\n%s", posts[1].Body, posts[2].Body)
			}
			b.checkPrefixes()
			if _, err := os.Stat(filepath.Join(fork.dir, "out", "c1.txt")); (err == nil) != slices.Contains(c.bodies, log.Body(asked)) {
				t.Errorf("the output in the fork: %v", err)
			}
			if _, err := os.Stat(filepath.Join(b.folder, "ran")); err == nil {
				t.Error("the command ran")
			}
			// Back before the calls the model is told that something ran.
			chat.rewind(find(t, chat.history(), says("Bake")))
			if n := notes.Due(readLog(t, chat.dir), false); (len(n.Notes) == 1) != slices.Contains(c.bodies, log.Body(asked)) {
				t.Errorf("then these are due: %q", n.Notes)
			}
		})
	}
}

func TestTheBooksAreClosed(t *testing.T) {
	asks := func(stop string, calls ...log.Call) log.Reply {
		for i := range calls {
			calls[i].Call = fmt.Sprintf("c%d", i+1)
			calls[i].ID = fmt.Sprintf("t%d", i+1)
		}
		return log.Reply{Stop: stop, Text: "Yes.", Calls: calls}
	}
	bake, slice := log.Call{Command: "bake"}, log.Call{Command: "slice"}
	runs := log.Command{Call: "c1", Command: "bake", Out: "out/c1.txt"}
	const cutOff = "[cut off when the program restarted. It may or may not have finished. Check before you run it again]"
	const closing = "\nend interrupted"
	for name, c := range map[string]struct {
		bodies []log.Body
		want   string
	}{
		"nothing is missing":   {[]log.Body{log.Reply{Text: "Yes."}, log.End{Turn: 1, How: log.EndDone}}, ""},
		"no reply":             {nil, "void interrupted\nend interrupted"},
		"a try was void":       {[]log.Body{log.Void{Request: 5}}, "end interrupted"},
		"the reply is the end": {[]log.Body{asks(log.StopEnd)}, "end done"},
		"it was refused":       {[]log.Body{asks(log.StopRefusal, bake)}, "result c1 not run [not run: the model refused to go on]\nend refused"},
		"it was too long":      {[]log.Body{asks(log.StopLength)}, "end length"},
		"a call was too long":  {[]log.Body{asks(log.StopLength, bake)}, "result c1 not run [not run: the reply was cut at its length limit]" + closing},
		"the window was full":  {[]log.Body{asks(log.StopWindow)}, "end failed too big: the chat has filled the model's window"},
		"with a call":          {[]log.Body{asks(log.StopWindow, bake)}, "result c1 not run [not run: the reply was cut at its length limit]" + closing},
		"it was stopped":       {[]log.Body{log.Reply{Cut: true, Text: "Ye"}}, "end interrupted"},
		"a command ran": {
			[]log.Body{asks(log.StopToolUse, bake, slice), runs},
			"result c1 unknown [its output can't be read: no such file or directory]\n" + cutOff +
				"\nresult c2 not run [not run: the program was closed]" + closing,
		},
		"the program crashed again in here": {
			[]log.Body{asks(log.StopToolUse, bake, slice, slice), runs, log.Result{Call: "c1", How: log.HowUnknown}},
			"result c2 not run [not run: the program was closed]\nresult c3 not run [not run: the program was closed]" + closing,
		},
		"a command was about to run": {
			[]log.Body{asks(log.StopToolUse, log.Call{Bad: "{"}, bake)},
			"result c1 not run [not run: the arguments were not valid JSON: {]\nresult c2 not run [not run: the program was closed]" + closing,
		},
		"a command ran in the background": {
			[]log.Body{asks(log.StopToolUse, bake, slice), runs, log.Result{Call: "c1", How: log.HowRunning}},
			"result c2 not run [not run: the command before it is still running]\nended c1 unknown" + closing,
		},
		"and had ended": {
			[]log.Body{asks(log.StopToolUse, bake), runs, log.Result{Call: "c1", How: log.HowRunning}, log.Ended{Call: "c1", How: log.HowEnded}},
			"end interrupted",
		},
		"a command left something behind": {
			[]log.Body{asks(log.StopToolUse, bake), runs, log.Result{Call: "c1", Left: true}, log.End{Turn: 1, How: log.EndStopped}},
			"ended c1 unknown",
		},
		"it was rewound": {
			[]log.Body{asks(log.StopToolUse, bake), runs, log.Result{Call: "c1", How: log.HowRunning}, log.Reply{Text: "Yes."}, log.Rewind{To: 4}},
			"ended c1 unknown",
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, fake.Reply{fake.Text("Here.")})
			before := append([]log.Body{log.Turn{Turn: 1}, log.Input{Text: "Bake"}, log.Request{For: log.ForTurn}}, c.bodies...)
			chat := b.written(before...)
			var added []Event
			for e, err := range chat.History(t.Context()) {
				b.must(err)
				if e.N > int64(len(before)+2) {
					added = append(added, e)
				}
			}
			if got := script(added); got != c.want {
				t.Errorf("got\n%s\nwant\n%s", got, c.want)
			}
			chat.say("Are you there?")
			if end := chat.ends(2); end.How != "done" {
				t.Errorf("the next turn ended as %+v, %v", end, end.Error)
			}
			if again := openBooks(readLog(t, chat.dir)); !again.closed() {
				t.Errorf("left open: %+v", again)
			}
		})
	}
}

// What can't be ended is named, or nobody would know that it still runs.
func TestAResultNamesWhatStillRuns(t *testing.T) {
	calls := []log.Call{{Call: "c2", Command: "bake"}}
	b := &books{
		reply:   log.Reply{Stop: log.StopToolUse, Calls: calls},
		open:    calls,
		started: []log.Command{{Call: "c1"}, {Call: "c2"}},
	}
	results := (&Session{}).results(b, [][]int{{7}, {8, 9}})
	want := shell.CutOff + "\n[these processes could not be ended: 8 9]"
	if r, ok := results[0].(log.Result); !ok || len(results) != 1 || r.Text != want {
		t.Errorf("got %+v", results)
	}
}

func readLog(t *testing.T, dir string) []log.Record {
	t.Helper()
	l, records, err := log.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return records
}

// What a fork was copied from is another chat's.
func TestAForkClosesOnlyItsOwnBooks(t *testing.T) {
	records := []log.Record{{N: 1, Body: log.Session{From: &log.From{ID: "a", At: 5}}}}
	add := func(bodies ...log.Body) {
		for _, b := range bodies {
			records = append(records, log.Record{N: int64(len(records) + 1), Body: b})
		}
	}
	add(log.Options{}, log.Turn{Turn: 1}, log.Command{Call: "c1"}, log.Result{Call: "c1", How: log.HowRunning})
	if b := openBooks(records); !b.closed() {
		t.Errorf("open is %+v", b)
	}
	add(log.Turn{Turn: 2}, log.Command{Call: "c2"}, log.Result{Call: "c2", How: log.HowRunning})
	if b := openBooks(records); b.turn != 2 || len(b.started) != 1 || b.started[0].Call != "c2" {
		t.Errorf("open is %+v", b)
	}
}

// A log that ends anywhere makes a chat that goes on, and no command runs
// again.
func TestCutAnywhere(t *testing.T) { both(t, testCutAnywhere) }

func testCutAnywhere(t *testing.T, over API) {
	b := newBakery(
		t, nil,
		fake.Reply{fake.Thinking("Hm"), fake.Text("I'll look."), fake.Command{Command: "echo rye"}, fake.Arguments("{"), fake.Command{Command: "exit 1"}},
		fake.Reply{fake.Command{Command: server, Wait: 1}, fake.Command{Command: "echo never"}},
		fake.Reply{fake.Thinking("Yes"), fake.Text("It runs.")},
		fake.Reply{fake.Text("It ended.")},
		fake.HTTPError{Status: 413, Body: "too large"}, fake.Reply{fake.Thinking("Hm"), fake.Text("Smaller.")},
		fake.Reply{fake.Text("The user starts servers.")},
	)
	b.over(over)
	c := b.create()
	c.say("Start the server")
	c.ends(1)
	b.touch("stop")
	c.ends(2)
	c.say("And now?")
	c.ends(3)
	c.compact("", false)
	c.ends(4)
	c.rewind(find(t, c.history(), says("And now?")))
	b.server.Add(fake.Reply{fake.Command{Command: "echo oat"}}, fake.Reply{fake.Thinking("So"), fake.Text("Oat.")})
	c.asks("And here?")
	fork := c.fork(0, t.TempDir())
	b.server.Add(fake.Reply{fake.Command{Command: "echo bun"}}, fake.Reply{fake.Thinking("So"), fake.Text("Bun.")})
	fork.asks("And there?")
	c.sameWhenReadBack()
	fork.sameWhenReadBack()
	b.cutAnywhere(c, 2) // a chat without a model takes no message
	copied := find(t, fork.events(), func(OptionsChanged) bool { return true }) - 1
	b.cutAnywhere(fork, copied) // before that there is no fork
}

// cutAnywhere ends the log of a closed chat in and after each line after the
// first few, and goes on from there each time.
func (b *bakery) cutAnywhere(c *chat, first int64) {
	t := b.t
	t.Helper()
	path := filepath.Join(c.dir, "log.jsonl")
	whole, err := os.ReadFile(path)
	b.must(err)

	var sizes []int
	at := 0
	for line := range strings.Lines(string(whole)) {
		if at > 0 {
			sizes = append(sizes, at)
		}
		sizes = append(sizes, at+len(line)-1) // all but its end
		at += len(line)
	}
	for i, size := range sizes[2*first-1:] {
		b.must(os.WriteFile(path, whole[:size], 0o600))
		b.server.Add(fake.Reply{fake.Thinking("Again"), fake.Text("Here.")})
		s, err := b.Open(t.Context(), c.id)
		b.must(err)
		seen := s.live.last()
		again := b.watch(s)
		if _, err := view.Answered(readLog(t, c.dir)); i%2 == 0 || err != nil { // nothing to go on from
			again.say("Go on")
		} else {
			b.must(again.Continue(t.Context()))
		}
		again.wait("end", func(events []Event) bool {
			if len(events) == 0 {
				return false
			}
			last := events[len(events)-1]
			end, ok := last.Body.(TurnEnded)
			return ok && last.N > seen && end.How == "done"
		})
		b.must(again.Close(t.Context()))
		<-again.done
		for _, e := range again.events() {
			if _, ran := e.Body.(CommandStarted); ran && e.N > seen {
				t.Fatalf("cut at %d a command ran again:\n%s", size, script(again.events()))
			}
		}
	}
}

const crashEnv = "DESHI_TEST_CRASH"

// TestCrashHelper is the program that crashes. It works in the folder it is
// started in. Its time limit ends it if nobody else does.
func TestCrashHelper(t *testing.T) {
	if os.Getenv(crashEnv) == "" {
		t.Skip("run by TestAnotherProgramCrashes")
	}
	folder, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	c := Config{Home: filepath.Join(folder, "home"), Program: "the bakery"}
	sessions := make(chan *Session, 1)
	if point := os.Getenv(crashEnv); point == beforeRecord || point == afterRecord {
		c.Env = holdsAt(point, sessions)
	}
	h, err := newHarness(c, new(keys.Memory).Store())
	if err != nil {
		t.Fatal(err)
	}
	s, err := h.Create(t.Context(), folder, Options{Connection: "oven", Model: "baker-1"})
	if err != nil {
		t.Fatal(err)
	}
	sessions <- s
	if err := s.Send(t.Context(), Prompt{Text: "Start two servers"}); err != nil {
		t.Fatal(err)
	}
	for e, err := range s.Events(t.Context(), 0) {
		if err != nil {
			t.Fatal(err)
		}
		o, ok := e.Body.(Output)
		if e.Body.event() == os.Getenv(crashEnv) || ok && "output "+o.Call == os.Getenv(crashEnv) {
			_, _ = fmt.Fprintln(os.Stdout, "chat", s.Info().ID)
			break
		}
	}
	time.Sleep(time.Minute)
}

// tellKey adds the connection "oven", whose key other programs find in a
// variable: they have a key store of their own.
func (b *bakery) tellKey(variable string) {
	b.t.Helper()
	b.t.Setenv(variable, secret)
	connections, err := b.Connections()
	b.must(err)
	oven := connections[0]
	oven.Name, oven.KeyEnv = "oven", variable
	b.must(b.SaveConnection(oven))
	if _, err := b.Refresh(b.t.Context(), "oven"); err != nil {
		b.t.Fatal(err)
	}
}

// crashes runs TestCrashHelper in a folder until an event has come: "output c2",
// or "command", or until it is held at beforeRecord or afterRecord. It gives its chat, what kills it, and its process.
func (b *bakery) crashes(folder, until string) (id string, crash func(), pid int) {
	b.t.Helper()
	helper := exec.Command(os.Args[0], "-test.run=^TestCrashHelper$", "-test.v", "-test.timeout=60s")
	helper.Dir = folder
	helper.Env = append(os.Environ(), crashEnv+"="+until)
	stdout, err := helper.StdoutPipe()
	b.must(err)
	b.must(helper.Start())
	crash = func() {
		_ = helper.Process.Kill()
		_ = helper.Wait()
	}
	b.t.Cleanup(crash)
	for lines := bufio.NewScanner(stdout); id == "" && lines.Scan(); {
		if n, ok := strings.CutPrefix(lines.Text(), "chat "); ok {
			id = n
		}
	}
	if id == "" {
		b.t.Fatal("the helper started nothing")
	}
	return id, crash, helper.Process.Pid
}

func TestAnotherProgramCrashes(t *testing.T) {
	folder, err := filepath.EvalSymlinks(t.TempDir()) // as the helper will see it
	if err != nil {
		t.Fatal(err)
	}
	b := newBakery(
		t, func(c *Config) { c.Home = filepath.Join(folder, "home") },
		fake.Reply{fake.Command{Command: server, Wait: 1}},
		fake.Reply{fake.Command{Command: server}, fake.Command{Command: "touch never"}},
		fake.Reply{fake.Text("Both are gone.")},
	)
	b.tellKey("OVEN_KEY")
	id, crash, helper := b.crashes(folder, "output c2")

	s, err := b.Open(t.Context(), id)
	b.must(err)
	for name, err := range map[string]error{
		"a message":         s.Send(t.Context(), Prompt{Text: "Hello?"}),
		"another model":     s.SetOptions(t.Context(), Options{Connection: "work", Model: "baker-1"}),
		"a stopped command": s.StopCommand(t.Context(), "c1"),
	} {
		busy, ok := errors.AsType[*BusyError](err)
		if !ok || busy.Program != "the bakery" || busy.PID != helper || !strings.HasPrefix(busy.Command, "echo ready") {
			t.Errorf("%s: got %+v, %v", name, busy, err)
		}
	}
	var pids []int
	for e, err := range s.History(t.Context()) {
		b.must(err)
		if started, ok := e.Body.(CommandStarted); ok {
			pids = append(pids, started.PID)
		}
	}
	if len(pids) != 2 {
		t.Fatalf("the commands have the processes %v", pids)
	}

	crash()
	c := b.watch(s)
	c.say("What now?")
	c.ends(2)
	got := told(c.closeAndCompare())
	for _, want := range []string{
		"\ncommand\nresult c2 unknown ready\n[cut off when the program restarted. It may or may not have finished. Check before you run it again]" +
			"\nresult c3 not run [not run: the program was closed]\nended c1 unknown\nend interrupted\nturn\n",
		": cut off when the program that ran it ended. Output: ",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
	if strings.Contains(got, "Hello?") {
		t.Errorf("a message that was not taken is in\n%s", got)
	}
	for _, pid := range pids {
		for until := time.Now().Add(5 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(until) {
				t.Fatalf("the process %d lives", pid)
			}
		}
	}
}

// Two harnesses in one program are as two programs.
func TestAChatIsFreeWhenItIsQuiet(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Command{Command: server, Wait: 1}}, fake.Reply{fake.Text("It runs.")}, fake.Reply{fake.Text("Yes.")})
	c := b.create()
	c.say("Start the server")
	c.ends(1)
	other, err := newHarness(b.config, b.memory.Store())
	b.must(err)
	s, err := other.Open(t.Context(), c.id)
	b.must(err)
	inUse := func(err error) bool {
		_, ok := errors.AsType[*BusyError](err)
		return ok
	}
	if err := s.Send(t.Context(), Prompt{Text: "Hello?"}); !inUse(err) || !strings.HasPrefix(err.Error(), "the chat is in use by tests: this runs there: echo ready") {
		t.Errorf("a message: %v", err)
	}
	if err := other.Delete(t.Context(), c.id); !inUse(err) {
		t.Errorf("a delete: %v", err)
	}
	if err := s.Stop(t.Context()); !inUse(err) {
		t.Errorf("Stop: %v", err)
	}
	b.must(c.StopCommand(t.Context(), "c1"))
	b.must(s.Send(t.Context(), Prompt{Text: "Hello?"}))
	b.must(other.Close(t.Context()))
}
