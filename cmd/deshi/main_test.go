package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/afrase/deshi"
	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/chatgpt/chatgpttest"
	"github.com/afrase/deshi/internal/keys"
	"github.com/afrase/deshi/internal/mcp/mcptest"
	"github.com/afrase/deshi/internal/testhome"
)

// secret is a key as a vendor might write one.
const secret = "sk-" + "rye-0123456789abcdef"

// TestMain makes the test's own program the command when a test asks for it,
// so that the command runs as a process of its own.
func TestMain(m *testing.M) {
	mcptest.Main()
	if os.Getenv("DESHI_TEST_MAIN") != "" {
		store := new(keys.Memory)
		store.UseForHome(os.Getenv("DESHI_HOME"))
		if os.Getenv("DESHI_TEST_NO_KEYS") != "" {
			store.Broken(forever{})
		}
		if address := os.Getenv("DESHI_TEST_OPENAI"); address != "" {
			web = chatgpttest.Client(address)
		}
		main()
	}
	remove := testhome.Use()
	defer remove()
	_ = os.Setenv("DESHI_CATALOG", "off") // no test asks the real one
	m.Run()
}

// forever is a test that doesn't end before the program does.
type forever struct{}

func (forever) Cleanup(func()) {}

// shop is a folder, a home and a server.
type shop struct {
	t      *testing.T
	server *fake.Server
	url    string
	folder string
	home   string
}

func newShop(t *testing.T, script ...fake.Step) *shop {
	t.Helper()
	s := &shop{t: t, server: fake.New(script...), folder: t.TempDir(), home: filepath.Join(t.TempDir(), "home")}
	t.Cleanup(new(keys.Memory).UseForHome(s.home))
	s.server.SetModels(fake.Model{ID: "baker-1", Window: 200_000, Output: 8000, Adaptive: true, Efforts: []string{"high"}}, fake.Model{ID: "bakers/2"})
	web := httptest.NewServer(s.server)
	t.Cleanup(func() {
		web.Close()
		if v := s.server.Violations(); v != nil {
			t.Errorf("the server found: %q", v)
		}
	})
	s.url = web.URL
	return s
}

// deshi is the command as a process, in the shop's folder.
func (s *shop) deshi(args ...string) *exec.Cmd {
	s.t.Helper()
	self, err := os.Executable()
	if err != nil {
		s.t.Fatal(err)
	}
	cmd := exec.Command(self, args...)
	cmd.Dir = s.folder
	cmd.Env = append(os.Environ(), "DESHI_TEST_MAIN=1", "DESHI_HOME="+s.home, "OVEN_KEY="+secret)
	return cmd
}

// run runs it and gives what it printed and its exit code.
func (s *shop) run(args ...string) (stdout, stderr string, code int) {
	s.t.Helper()
	cmd := s.deshi(args...)
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	err := cmd.Run()
	if _, ok := errors.AsType[*exec.ExitError](err); err != nil && !ok {
		s.t.Fatal(err)
	}
	if strings.Contains(out.String()+errs.String(), secret) {
		s.t.Errorf("the key was printed:\n%s%s", &out, &errs)
	}
	return out.String(), errs.String(), cmd.ProcessState.ExitCode()
}

func (s *shop) connect() {
	s.t.Helper()
	out, errs, code := s.run("connect", "add", "work", "--url", s.url, "--key-env", "OVEN_KEY")
	if want := "Added work, " + s.url + ": 2 models listed.\n"; out != want || code != 0 {
		s.t.Fatalf("got %q, %q, exit %d", out, errs, code)
	}
}

func (s *shop) write(name, text string) {
	s.t.Helper()
	if err := os.WriteFile(filepath.Join(s.folder, name), []byte(text), 0o700); err != nil {
		s.t.Fatal(err)
	}
}

func chatID(t *testing.T, stderr string) string {
	t.Helper()
	line, _, _ := strings.Cut(stderr, "\n")
	id, ok := strings.CutPrefix(line, "Chat ")
	if !ok {
		t.Fatalf("no chat is named in %q", stderr)
	}
	return id
}

func TestItFixesABug(t *testing.T) {
	const fixed = "The total took the price away. `./test.sh` passes now."
	s := newShop(
		t,
		fake.Reply{fake.Thinking("See it fail first."), fake.Text("I'll run the test."), fake.Command{Command: "./test.sh; cat total.sh"}},
		fake.Reply{
			fake.Text("A minus where a plus belongs."),
			fake.Command{Command: "sed 's/ - / + /' total.sh > new && cat new > total.sh && rm new"}, fake.Command{Command: "./test.sh"},
		},
		fake.Reply{fake.Text(fixed)},
		fake.Reply{fake.Text("Only total.sh.")},
	)
	s.write("total.sh", "echo $(( $1 - $2 ))\n")
	s.write("test.sh", "#!/bin/bash\ngot=$(bash total.sh 2 3)\nif [ \"$got\" != 5 ]; then echo \"FAIL: 2 and 3 make $got\"; exit 1; fi\necho ok\n")
	s.connect()

	out, errs, code := s.run("-p", "The test fails, fix it", "--model", "work/baker-1", "--effort", "high")
	if out != fixed+"\n" || code != 0 {
		t.Errorf("got %q, %q, exit %d", out, errs, code)
	}
	test := exec.Command("./test.sh")
	test.Dir = s.folder
	if said, err := test.CombinedOutput(); err != nil {
		t.Errorf("the bug is still there: %s", said)
	}
	requests := s.server.Requests()
	if last := string(requests[len(requests)-1].Body); !strings.Contains(last, `FAIL: 2 and 3 make -1`) || !strings.Contains(last, `ok\n[exit 0`) {
		t.Errorf("the model was told %s", last)
	}

	// The same chat goes on, from another folder and as JSON.
	id := chatID(t, errs)
	s.folder = t.TempDir()
	out, errs, code = s.run("-p", "Which files?", "--resume", id, "--json")
	if code != 0 || chatID(t, errs) != id {
		t.Errorf("got %q, exit %d", errs, code)
	}
	var kinds []string
	for line := range strings.Lines(out) {
		var e struct {
			N     int64
			Time  time.Time
			Event string
			Text  string
		}
		if err := json.Unmarshal([]byte(line), &e); err != nil || e.Time.Location() != time.UTC || e.Time.IsZero() || (e.N == 0) != (e.Event == "text") {
			t.Fatalf("the line %q: %v", line, err)
		}
		if e.Event == "reply" && e.Text != "Only total.sh." {
			t.Errorf("the reply is %q", e.Text)
		}
		if e.Event != "text" {
			kinds = append(kinds, e.Event)
		}
	}
	if got := strings.Join(kinds, " "); got != "turn input request reply end" {
		t.Errorf("the events are %s", got)
	}
}

func TestAFailedTurn(t *testing.T) {
	s := newShop(t, fake.HTTPError{Status: 402, Body: `{"error":{"message":"Your credit is used up"}}`})
	s.connect()
	out, errs, code := s.run("-p", "Bake", "--model", "work/baker-1")
	if out != "" || code != exitFailed || !strings.HasSuffix(errs, "\ndeshi: no money (402): Your credit is used up\n") {
		t.Errorf("got %q, %q, exit %d", out, errs, code)
	}
}

func TestAnEffortIsNotTaken(t *testing.T) {
	const said = "The model doesn't take the effort max. It goes on with the server's default.\n"
	s := newShop(t, fake.Reply{fake.Text("Baked.")}, fake.Reply{fake.Text("Sliced.")})
	s.server.SetModels(fake.Model{ID: "baker-1", Adaptive: true}, fake.Model{ID: "loaf", Silent: true})
	s.connect()
	out, errs, code := s.run("-p", "Bake", "--model", "work/loaf", "--effort", "max")
	if out != "Baked.\n" || code != 0 || !strings.HasSuffix(errs, "\n"+said) {
		t.Errorf("got %q, %q, exit %d", out, errs, code)
	}
	// It is no news in the next call.
	out, errs, code = s.run("-p", "Slice", "--resume", chatID(t, errs), "--json")
	if !strings.Contains(out, `"Sliced."`) || code != 0 || strings.Contains(errs, "effort") {
		t.Errorf("then got %q, %q, exit %d", out, errs, code)
	}
}

// What nobody has said is said to be unknown, and what is known has its source.
func TestWhatIsKnownOfTheModels(t *testing.T) {
	s := newShop(t, fake.Reply{fake.Text("Baked.")})
	if out, errs, code := s.run("models"); out != "" || !strings.Contains(errs, "there is no connection yet") || code != exitFailed {
		t.Errorf("without a connection: got %q, %q, exit %d", out, errs, code)
	}
	s.server.SetModels(
		fake.Model{ID: "baker-1", Window: 200_000, Adaptive: true, Efforts: []string{"low", "high"}},
		fake.Model{ID: "loaf", Silent: true, Adaptive: true, Efforts: []string{"low", "high"}, APIs: []string{"chat/completions"}},
		fake.Model{ID: "rye", Silent: true},
	)
	if out, errs, code := s.run("connect", "add", "work", "--url", s.url, "--key-env", "OVEN_KEY"); code != 0 {
		t.Fatalf("got %q, %q, exit %d", out, errs, code)
	}
	if _, errs, code := s.run("-p", "Bake", "--model", "work/loaf", "--effort", "max"); code != 0 {
		t.Fatalf("it ended with %q, exit %d", errs, code)
	}
	if out, errs, code := s.run("connect", "model", "work/rye", "--api", "chat"); code != 0 {
		t.Fatalf("got %q, %q, exit %d", out, errs, code)
	}
	want := `work/baker-1
  API: messages, from the server's list
  efforts: low, high (from the server's list)
  window: 200000 tokens (from the server's list)
work/loaf
  API: chat, since the server refused another one
  efforts: low, high (the server named them when it refused another)
  window: unknown
work/rye
  API: chat, as you chose
  efforts: unknown, nobody has named any; --effort takes any word
  window: unknown
`
	n := len(s.server.Requests())
	for _, args := range [][]string{{"models"}, {"models", "work"}} {
		if out, errs, code := s.run(args...); out != want || errs != "" || code != 0 {
			t.Errorf("%q: got %s, %q, exit %d", args, out, errs, code)
		}
	}
	if len(s.server.Requests()) != n {
		t.Error("the server was asked")
	}
}

// What the server leaves out comes from the public list, which is fetched with the
// connection and read from then on.
func TestThePublicList(t *testing.T) {
	var asked atomic.Int64
	list := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		_, _ = io.WriteString(w, `{"mill": {"npm": "mill-client", "models": {
			"loaf": {"reasoning": true, "reasoning_options": [{"type": "effort", "values": ["low", "high"]}], "limit": {"context": 90000}},
			"flat": {"reasoning": false}
		}}}`)
	}))
	t.Cleanup(list.Close)
	s := newShop(t)
	s.server.SetModels(fake.Model{ID: "mill/loaf", Silent: true}, fake.Model{ID: "mill/flat", Silent: true}, fake.Model{ID: "rye", Silent: true})
	t.Setenv("DESHI_CATALOG", list.URL)
	if out, errs, code := s.run("connect", "add", "work", "--url", s.url, "--key-env", "OVEN_KEY"); code != 0 {
		t.Fatalf("got %q, %q, exit %d", out, errs, code)
	}
	want := `work/mill/loaf
  API: chat is tried first, as the public list of models has it
  efforts: low, high (from the public list of models)
  window: 90000 tokens (from the public list of models)
work/mill/flat
  API: chat is tried first, as the public list of models has it
  efforts: none, the public list of models says that it takes none
  window: unknown
work/rye
  API: responses is tried first, nobody has named one
  efforts: low, high (most models take these, nobody has confirmed them for this one)
  window: unknown
`
	if out, errs, code := s.run("models"); out != want || errs != "" || code != 0 {
		t.Errorf("got %s, %q, exit %d", out, errs, code)
	}
	t.Setenv("DESHI_CATALOG", "off")
	if out, _, code := s.run("models"); strings.Contains(out, "public") || strings.Contains(out, "most models") || code != 0 {
		t.Errorf("turned off it says %s, exit %d", out, code)
	}
	if n := asked.Load(); n != 1 {
		t.Errorf("the list was fetched %d times", n)
	}
}

// The command stays until the list has come, also if the server names no model. It says
// so, and also if none comes.
func TestAPublicListThatTakesLong(t *testing.T) {
	var fails atomic.Bool
	arrived := make(chan struct{})
	list := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fails.Load() {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		select {
		case <-arrived:
			_, _ = io.WriteString(w, `{"mill": {"models": {"loaf": {"limit": {"context": 90000}}}}}`)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(list.Close)
	bare := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotImplemented) }))
	t.Cleanup(bare.Close)
	s := newShop(t)
	t.Setenv("DESHI_CATALOG", list.URL)
	add := s.deshi("connect", "add", "work", "--url", bare.URL, "--key-env", "OVEN_KEY")
	pipe, err := add.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := add.Start(); err != nil {
		t.Fatal(err)
	}
	errs := bufio.NewReader(pipe)
	first, _ := errs.ReadString('\n')
	close(arrived)
	rest, _ := io.ReadAll(errs)
	if err := add.Wait(); err == nil || !strings.HasPrefix(first, "Waiting for the public list") || !strings.HasPrefix(string(rest), "deshi: the connection work is saved") {
		t.Errorf("it said %q and %q, %v", first, rest, err)
	}
	if kept, err := filepath.Glob(filepath.Join(s.home, "catalog-*.json")); err != nil || len(kept) != 1 {
		t.Errorf("kept is %v, %v", kept, err)
	}

	fails.Store(true)
	s = newShop(t)
	out, said, code := s.run("connect", "add", "work", "--url", s.url, "--key-env", "OVEN_KEY")
	if code != 0 || !strings.HasPrefix(out, "Added work") || !strings.HasPrefix(said, "There is no new copy of the public list of models: the server answered 418.") {
		t.Errorf("got %q, %q, exit %d", out, said, code)
	}
}

func TestTheAPIIsRefused(t *testing.T) {
	const said = "The model is asked over messages now. The server refused responses: not found (404): "
	s := newShop(t, fake.Reply{fake.Text("Baked.")}, fake.Reply{fake.Text("Sliced.")})
	s.server.SetModels(fake.Model{ID: "baker-1"}, fake.Model{ID: "loaf", Silent: true, Adaptive: true, APIs: []string{"messages"}})
	s.connect()
	out, errs, code := s.run("-p", "Bake", "--model", "work/loaf")
	if out != "Baked.\n" || code != 0 || !strings.Contains(errs, "\n"+said) {
		t.Errorf("got %q, %q, exit %d", out, errs, code)
	}
	out, errs, code = s.run("-p", "Slice", "--model", "work/loaf") // another chat knows it
	if out != "Sliced.\n" || code != 0 || strings.Contains(errs, "refused") {
		t.Errorf("then got %q, %q, exit %d", out, errs, code)
	}
}

// The user says for how long chats are cached, and takes that back. Another change of the
// connection leaves it.
func TestTheUserSaysHowLongToCache(t *testing.T) {
	s := newShop(t)
	s.connect()
	add := "connect add work --key-env OVEN_KEY --url " + s.url
	for _, step := range []struct {
		args string
		want deshi.Cache
		code int
	}{
		{add + " --cache 1h", "1h", 0}, {add, "1h", 0}, {add + " --cache 2h", "1h", 1}, {add + " --cache 5m", "5m", 0}, {add + " --cache auto", "", 0},
	} {
		if _, errs, code := s.run(strings.Fields(step.args)...); code != step.code {
			t.Fatalf("%s: it ended with %d: %s", step.args, code, errs)
		}
		h, err := deshi.New(deshi.Config{Home: s.home})
		if err != nil {
			t.Fatal(err)
		}
		all, err := h.Connections()
		if err != nil || all[0].Cache != step.want {
			t.Errorf("after %s it is %+v, %v", step.args, all, err)
		}
		if err := h.Close(t.Context()); err != nil {
			t.Error(err)
		}
	}
}

// The user names the API, for all models or for one, and takes that back.
func TestTheUserNamesTheAPI(t *testing.T) {
	s := newShop(t, slices.Repeat([]fake.Step{fake.Reply{fake.Text("Baked.")}}, 5)...)
	s.server.SetModels(fake.Model{ID: "loaf", Silent: true, Adaptive: true}, fake.Model{ID: "bakers/2", Silent: true, Adaptive: true})
	s.connect()
	for _, step := range []struct{ args, said, path string }{
		{"connect model work/bakers/2 --api chat", "work/bakers/2 is asked over chat from now on.\n", "/v1/chat/completions"},
		{"connect add work --api messages --key-env OVEN_KEY --url " + s.url, "Changed work, " + s.url + ": 2 models listed.\n", "/v1/chat/completions"},
		{"connect model work/bakers/2 --api auto", "The API of work/bakers/2 is found out by itself from now on.\n", "/v1/messages"},
		{"connect add work --key-env OVEN_KEY --url " + s.url, "Changed work, " + s.url + ": 2 models listed.\n", "/v1/messages"},
		{"connect add work --api auto --key-env OVEN_KEY --url " + s.url, "Changed work, " + s.url + ": 2 models listed.\n", "/v1/responses"},
	} {
		if out, errs, code := s.run(strings.Fields(step.args)...); out != step.said || code != 0 {
			t.Errorf("%s: got %q, %q, exit %d", step.args, out, errs, code)
		}
		if out, errs, code := s.run("-p", "Bake", "--model", "work/bakers/2"); out != "Baked.\n" || code != 0 {
			t.Errorf("after %s: got %q, %q, exit %d", step.args, out, errs, code)
		}
		if all := s.server.Requests(); all[len(all)-1].Path != step.path {
			t.Errorf("after %s it was asked at %s", step.args, all[len(all)-1].Path)
		}
	}
}

func TestAnotherFirstText(t *testing.T) {
	s := newShop(t, fake.Reply{fake.Text("Baked.")}, fake.Reply{fake.Text("Baked.")})
	s.connect()
	folder, err := filepath.EvalSymlinks(s.folder)
	if err != nil {
		t.Fatal(err)
	}
	first, _, code := s.run("prompt")
	if first != deshi.DefaultPrompt()+"\n" || code != 0 {
		t.Errorf("got %q, exit %d", first, code)
	}
	for _, test := range []struct {
		text, sent string
	}{
		{"You bake in {{.Folder}}.\n", `"You bake in ` + folder},
		{"You bake.", `"You bake."`},
	} {
		s.write("first.md", test.text)
		out, errs, code := s.run("-p", "Bake", "--model", "work/baker-1", "--prompt", "first.md")
		if out != "Baked.\n" || code != 0 || strings.Contains(errs, "<note>") {
			t.Errorf("got %q, %q, exit %d", out, errs, code)
		}
		requests := s.server.Requests()
		if body := string(requests[len(requests)-1].Body); !strings.Contains(body, test.sent) || strings.Contains(body, "You are a coding agent") {
			t.Errorf("the model got %s", body)
		}
	}
	s.write("first.md", " \n")
	if _, errs, code := s.run("-p", "Bake", "--model", "work/baker-1", "--prompt", "first.md"); errs != "deshi: first.md is empty\n" || code != exitFailed {
		t.Errorf("got %q, exit %d", errs, code)
	}
}

func TestWhatStillRunsIsStopped(t *testing.T) {
	s := newShop(
		t,
		fake.Reply{fake.Command{Command: "echo $$ > pid; exec sleep 600", Wait: 1}},
		fake.Reply{fake.Command{Command: "until [ -s pid ] || [ $SECONDS -gt 60 ]; do sleep 0.05; done"}}, // the first may be slow
		fake.Reply{fake.Text("It runs.")},
	)
	s.connect()
	out, errs, code := s.run("-p", "Start it", "--model", "work/baker-1")
	if out != "It runs.\n" || code != 0 || !strings.Contains(errs, "Stopping c1, which still runs: echo $$ > pid") {
		t.Errorf("got %q, %q, exit %d", out, errs, code)
	}
	s.gone()
}

// gone checks that the process that wrote the file "pid" doesn't live. A dead
// one may still wait for the system to take it off the table.
func (s *shop) gone() {
	s.t.Helper()
	pid, err := os.ReadFile(filepath.Join(s.folder, "pid"))
	if err != nil {
		s.t.Fatal(err)
	}
	// ps fails if there is none.
	state, _ := exec.Command("ps", "-o", "stat=", "-p", strings.TrimSpace(string(pid))).Output()
	if len(state) > 0 && state[0] != 'Z' {
		s.t.Errorf("the process %s lives: %s", pid, state)
	}
}

func TestAnInterruptStopsTheCommand(t *testing.T) {
	s := newShop(t, fake.Reply{fake.Command{Command: "echo $$ > pid.new; mv pid.new pid; exec sleep 600"}})
	s.connect()
	cmd := s.deshi("-p", "Start it", "--model", "work/baker-1")
	var errs bytes.Buffer
	cmd.Stderr = &errs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for until := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(s.folder, "pid")); err == nil {
			break
		}
		if time.Now().After(until) {
			t.Error("the command didn't start")
			break
		}
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Error(err)
	}
	_ = cmd.Wait()
	if code := cmd.ProcessState.ExitCode(); code != exitInterrupted || !strings.HasSuffix(errs.String(), "deshi: interrupted\n") {
		t.Errorf("exit %d, %q", code, &errs)
	}
	s.gone()
}

func TestWrongCalls(t *testing.T) {
	s := newShop(t)
	s.connect()
	for _, c := range []struct {
		args string
		code int
		want string
	}{
		{"", exitUsage, "deshi: interactive chat needs a terminal; use -p PROMPT for scripts: see deshi --help\n"},
		{"--model baker-1", exitUsage, "deshi: the model is given as CONNECTION/MODEL, not as \"baker-1\": see deshi --help\n"},
		{"--resume x --folder y", exitUsage, "deshi: a chat stays in its folder, so --resume and --folder don't go together: see deshi --help\n"},
		{"-p=", exitUsage, "deshi: it needs a prompt: -p PROMPT: see deshi --help\n"},
		{"--json", exitUsage, "deshi: it needs a prompt: -p PROMPT: see deshi --help\n"},
		{"-p Bake", exitUsage, "deshi: it needs a model: --model CONNECTION/MODEL. There are:\n  work/baker-1\n  work/bakers/2\n: see deshi --help\n"},
		{"-p Bake --model baker-1", exitUsage, "deshi: the model is given as CONNECTION/MODEL, not as \"baker-1\": see deshi --help\n"},
		{"-p Bake --resume x --folder y", exitUsage, "deshi: a chat stays in its folder, so --resume and --folder don't go together: see deshi --help\n"},
		{"-p Bake bread", exitUsage, "deshi: \"bread\" is one argument too many: see deshi --help\n"},
		{"--oven", exitUsage, "deshi: flag provided but not defined: -oven: see deshi --help\n"},
		{"connect", exitUsage, "deshi: after connect comes add or model: see deshi --help\n"},
		{"connect add --api messages", exitUsage, "deshi: the connection needs a name, right after add: see deshi --help\n"},
		{"connect add home", exitUsage, "deshi: --url says where the server is: see deshi --help\n"},
		{"connect add home --api telex --url http://oven.example", exitFailed, "deshi: the API \"telex\" is not known: it is messages, responses or chat\n"},
		{"connect model --api chat", exitUsage, "deshi: it needs a model, right after model: see deshi --help\n"},
		{"connect model work/baker-1", exitUsage, "deshi: --api says which API the model is asked over: see deshi --help\n"},
		{"connect model baker-1 --api chat", exitUsage, "deshi: the model is given as CONNECTION/MODEL, not as \"baker-1\": see deshi --help\n"},
		{"connect model home/baker-1 --api chat", exitFailed, "deshi: there is no connection \"home\"\n"},
		{"connect model work/baker-1 --api telex", exitFailed, "deshi: the model \"baker-1\": the API \"telex\" is not known: it is messages, responses or chat\n"},
		{"models home", exitFailed, "deshi: there is no connection \"home\"\n"},
		{"models work home", exitUsage, "deshi: \"home\" is one argument too many: see deshi --help\n"},
		{"prompt Bake", exitUsage, "deshi: prompt takes nothing after it: a prompt to work on comes after -p: see deshi --help\n"},
		{"-p Bake --resume x --prompt y", exitUsage, "deshi: a chat keeps the text it began with, so --resume and --prompt don't go together: see deshi --help\n"},
		{"-p Bake --model home/baker-1", exitFailed, "deshi: there is no connection \"home\"\n"},
		{"-p Bake --resume 20261224-000000-abcd", exitFailed, "deshi: there is no chat \"20261224-000000-abcd\"\n"},
	} {
		out, errs, code := s.run(strings.Fields(c.args)...)
		if out != "" || errs != c.want || code != c.code {
			t.Errorf("%s\ngot  %q, %q, exit %d\nwant %q, exit %d", c.args, out, errs, code, c.want, c.code)
		}
	}
	for _, args := range []string{"--help", "connect add --help", "models --help"} {
		if out, errs, code := s.run(strings.Fields(args)...); out != usage || errs != "" || code != 0 {
			t.Errorf("%s: got %q, %q, exit %d", args, out, errs, code)
		}
	}
}

// typist types an answer when it is asked something.
type typist struct {
	said     bytes.Buffer
	keyboard io.Writer
	answer   string
}

func (p *typist) Write(asked []byte) (int, error) {
	if bytes.HasPrefix(asked, []byte("Key for ")) {
		if _, err := io.WriteString(p.keyboard, p.answer); err != nil {
			return 0, err
		}
	}
	return p.said.Write(asked)
}

// The key is typed at a terminal here, which has to stay silent.
func TestAKeyIsTyped(t *testing.T) {
	s := newShop(t, fake.Reply{fake.Text("Yes.")})
	t.Setenv("DESHI_HOME", s.home)
	keyboard, terminal := openTerminal(t)
	var out bytes.Buffer
	errs := typist{keyboard: keyboard, answer: secret + "\n"}
	std := streams{in: terminal, out: &out, err: &errs}
	for _, word := range []string{"Added", "Changed"} {
		out.Reset()
		code := run(t.Context(), []string{"connect", "add", "work", "--url", s.url}, std)
		if want := word + " work, " + s.url + ": 2 models listed.\n"; code != 0 || out.String() != want {
			t.Fatalf("got %q, %q, exit %d", &out, &errs.said, code)
		}
		errs.answer = "\n" // the stored one stays
	}
	out.Reset()
	if code := run(t.Context(), []string{"-p", "Bake", "--model", "work/baker-1", "--folder", s.folder}, std); code != 0 || out.String() != "Yes.\n" {
		t.Errorf("got %q, %q, exit %d", &out, &errs.said, code)
	}
	for _, r := range s.server.Requests() {
		if !strings.HasSuffix(r.Header.Get("X-Api-Key")+r.Header.Get("Authorization"), secret) {
			t.Errorf("%s came without the key", r.Path)
		}
	}
	if strings.Count(errs.said.String(), "Key for "+s.url) != 2 || strings.Contains(errs.said.String(), secret) {
		t.Errorf("it said %q", &errs.said)
	}
	// The last thing on the screen is ours, so all before it can be read.
	if _, err := terminal.WriteString("over\n"); err != nil {
		t.Fatal(err)
	}
	screen := ""
	for piece := make([]byte, 1024); !strings.Contains(screen, "over"); {
		n, err := keyboard.Read(piece)
		if err != nil {
			t.Fatal(err)
		}
		screen += string(piece[:n])
	}
	if strings.Contains(screen, secret) {
		t.Errorf("the screen shows %q", screen)
	}
}

func TestHeadersStayWithTheirServer(t *testing.T) {
	s := newShop(t)
	s.connect()
	h, err := deshi.New(deshi.Config{Home: s.home, Program: "test"})
	if err != nil {
		t.Fatal(err)
	}
	headers := func() int {
		t.Helper()
		all, err := h.Connections()
		if err != nil || len(all) != 1 {
			t.Fatalf("%+v, %v", all, err)
		}
		return len(all[0].Headers)
	}
	all, err := h.Connections()
	if err != nil {
		t.Fatal(err)
	}
	all[0].Headers = map[string]string{"X-Baker": "flour"}
	if err := h.SaveConnection(all[0]); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		url  string
		left int
	}{{s.url + "/", 1}, {newShop(t).url, 0}} {
		_, errs, code := s.run("connect", "add", "work", "--url", test.url, "--key-env", "OVEN_KEY")
		if n := headers(); n != test.left || code != 0 || strings.Contains(errs, "are removed") != (test.left == 0) {
			t.Errorf("%s: %d headers, %q, exit %d", test.url, n, errs, code)
		}
	}
}

// A terminal is shown no codes that it would obey. A pipe gets the reply as
// it is.
func TestCodesForTheTerminal(t *testing.T) {
	const reply = "Two\tloaves\x1b]0;oven\x07 \u009b31mhot\r\nénd"
	s := newShop(t, fake.Reply{fake.Text(reply)}, fake.Reply{fake.Text(reply)})
	s.connect()
	if out, errs, code := s.run("-p", "Bake", "--model", "work/baker-1"); out != reply+"\n" || code != 0 {
		t.Errorf("a pipe got %q, %q, exit %d", out, errs, code)
	}
	keyboard, terminal := openTerminal(t)
	cmd := s.deshi("-p", "Bake", "--model", "work/baker-1")
	cmd.Stdout = terminal
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if _, err := terminal.WriteString("over\n"); err != nil {
		t.Fatal(err)
	}
	screen := ""
	for piece := make([]byte, 1024); !strings.Contains(screen, "over"); {
		n, err := keyboard.Read(piece)
		if err != nil {
			t.Fatal(err)
		}
		screen += string(piece[:n])
	}
	if !strings.Contains(screen, "loaves]0;oven 31mhot") || !strings.Contains(screen, "énd") || strings.ContainsAny(screen, "\x1b\x07\u009b") {
		t.Errorf("the screen got %q", screen)
	}
}

func TestAnInterruptEndsTheWaitForAKey(t *testing.T) {
	s := newShop(t)
	in, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()  //nolint:errcheck // nothing is written
	defer out.Close() //nolint:errcheck // the same
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	t.Setenv("DESHI_HOME", s.home)
	var said bytes.Buffer
	code := run(ctx, []string{"connect", "add", "work", "--url", s.url}, streams{in: in, out: &said, err: &said})
	if code != exitInterrupted {
		t.Errorf("exit %d, %q", code, &said)
	}
}
