package main

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/afrase/deshi"
	"github.com/afrase/deshi/fake"
)

// TestMain keeps the tests away from the keys, the chats and the skills of whoever
// runs them.
func TestMain(m *testing.M) {
	fake.KeysInMemory(m)
	home, err := os.MkdirTemp("", "deshi-tui-test-home-")
	if err != nil {
		panic(err) // no test may go on in the real one
	}
	defer func() { _ = os.RemoveAll(home) }()
	for name, value := range map[string]string{"HOME": home, "DESHI_HOME": filepath.Join(home, "deshi"), "DESHI_CATALOG": "off"} {
		if err := os.Setenv(name, value); err != nil {
			panic(err)
		}
	}
	m.Run()
}

// screen runs the program without a terminal, and keeps what it shows.
type screen struct {
	*ui

	t       *testing.T
	program *tea.Program
	server  *fake.Server

	mu      sync.Mutex
	text    string
	changed chan struct{} // closed when there is another text
}

// Update is that of the ui, seen by the test.
func (s *screen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	_, cmd := s.ui.Update(msg)
	text := ansi.Strip(s.View().Content)
	s.mu.Lock()
	defer s.mu.Unlock()
	if text != s.text {
		s.text = text
		close(s.changed)
		s.changed = make(chan struct{})
	}
	return s, cmd
}

// bakery is a harness in a home of its own, with a server that plays the script.
func bakery(t *testing.T, script ...fake.Step) (*deshi.Harness, *fake.Server) {
	t.Helper()
	server := fake.New(script...)
	server.SetModels(
		fake.Model{ID: "baker-1", Window: 200_000, Output: 8000, Adaptive: true, Efforts: []string{"low", "high"}},
		fake.Model{ID: "baker-2", Window: 100_000, Output: 8000},
	)
	web := httptest.NewServer(server)
	h, err := deshi.New(deshi.Config{Home: t.TempDir(), Env: func(string) []string {
		return append(os.Environ(), "OVEN_KEY=rye")
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := h.Close(context.Background()); err != nil { // that of the test is over
			t.Error(err)
		}
		web.Close()
		if v := server.Violations(); v != nil {
			t.Errorf("the server found: %q", v)
		}
	})
	prices := &deshi.Prices{Input: new(1.0), Output: new(2.0), CacheRead: new(0.1), CacheWrite: new(1.0)}
	if err := h.SaveConnection(deshi.Connection{
		Name: "work", BaseURL: web.URL, KeyEnv: "OVEN_KEY", API: deshi.APIMessages,
		Models: map[string]deshi.Said{"baker-1": {Prices: prices}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Refresh(t.Context(), "work"); err != nil {
		t.Fatal(err)
	}
	return h, server
}

var baker = deshi.Options{Connection: "work", Model: "baker-1"}

// show starts the program. It ends before the harness does.
func show(t *testing.T, h *deshi.Harness, server *fake.Server, picked deshi.Options, chat *deshi.Session) *screen {
	t.Helper()
	s := &screen{ui: newUI(t.Context(), h, t.TempDir(), picked, chat), t: t, server: server, changed: make(chan struct{})}
	s.program = tea.NewProgram(s, tea.WithInput(nil), tea.WithOutput(discard{}), tea.WithWindowSize(100, 40), tea.WithoutSignalHandler())
	ended := make(chan error, 1)
	go func() {
		_, err := s.program.Run()
		ended <- err
	}()
	t.Cleanup(func() {
		s.program.Quit()
		if err := <-ended; err != nil {
			t.Error(err)
		}
	})
	return s
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

// see waits until the screen has all the texts and gives what it shows.
func (s *screen) see(texts ...string) string {
	s.t.Helper()
	return s.until(strings.Join(texts, ", "), func(shown string) bool {
		for _, text := range texts {
			if !strings.Contains(shown, text) {
				return false
			}
		}
		return true
	})
}

// gone waits until the screen no longer has the text.
func (s *screen) gone(text string) string {
	s.t.Helper()
	return s.until("no "+text, func(shown string) bool { return !strings.Contains(shown, text) })
}

func (s *screen) until(what string, ok func(string) bool) string {
	s.t.Helper()
	late := time.After(10 * time.Second)
	for {
		s.mu.Lock()
		text, changed := s.text, s.changed
		s.mu.Unlock()
		if text != "" && ok(text) {
			return text
		}
		select {
		case <-changed:
		case <-late:
			s.t.Fatalf("the screen never had %s:\n%s", what, text)
		}
	}
}

// keys presses keys by their names.
func (s *screen) keys(names ...string) {
	s.t.Helper()
	known := map[string]tea.Key{
		"enter": {Code: tea.KeyEnter}, "esc": {Code: tea.KeyEscape}, "tab": {Code: tea.KeyTab},
		"up": {Code: tea.KeyUp}, "down": {Code: tea.KeyDown}, "pgup": {Code: tea.KeyPgUp},
		"ctrl+c": {Code: 'c', Mod: tea.ModCtrl}, "ctrl+o": {Code: 'o', Mod: tea.ModCtrl}, "ctrl+x": {Code: 'x', Mod: tea.ModCtrl},
	}
	for _, name := range names {
		k, ok := known[name]
		if !ok {
			s.t.Fatalf("no key %q", name)
		}
		s.program.Send(tea.KeyPressMsg(k))
	}
}

func (s *screen) enter(text string) {
	s.t.Helper()
	s.program.Send(tea.PasteMsg{Content: text})
	s.keys("enter")
}

func TestAReplyStreamsAndIsCounted(t *testing.T) {
	more := make(chan struct{})
	h, server := bakery(t, fake.Reply{fake.Thinking("Rye or oats."), fake.Text("The rye "), fake.Silence(more), fake.Text("is done.")})
	s := show(t, h, server, baker, nil)
	s.see("A new chat in", "work/baker-1", "ready")
	if all, err := h.List(t.Context(), ""); err != nil || len(all) != 0 {
		t.Errorf("a look at the screen left %d chats, %v", len(all), err)
	}
	s.enter("Bake rye")
	shown := s.see("> Bake rye", "The rye", "+ Thinking", "working")
	if strings.Contains(shown, "is done.") {
		t.Errorf("the reply is there before its end:\n%s", shown)
	}
	close(more)
	s.see("is done.", "ready", "context", "of 200.0k", "about $0.")
	s.keys("ctrl+o")
	s.see("- Thinking", "Rye or oats.")
}

func TestAToolResultOpensAndCloses(t *testing.T) {
	h, server := bakery(t,
		fake.Reply{fake.Command{Command: "printf 'one\\ntwo\\033[31mred\\n'; exit 3"}},
		fake.Reply{fake.Text("It failed.")})
	s := show(t, h, server, baker, nil)
	s.enter("Count")
	shown := s.see("It failed.", "+ $ printf", "[exit 3")
	if strings.Contains(shown, "twored") {
		t.Errorf("a closed result shows its output:\n%s", shown)
	}
	s.keys("tab", "enter")
	s.see("- $ printf", "  one", "  twored", "enter opens and closes")
	s.keys("enter")
	s.see("+ $ printf")
	s.gone("twored")
	s.keys("esc")
	s.gone("enter opens and closes")
}

func TestACommandInTheBackground(t *testing.T) {
	h, server := bakery(t,
		fake.Reply{fake.Command{Command: "echo warm; exec sleep 600", Wait: 1}},
		fake.Reply{fake.Text("The oven is on.")})
	s := show(t, h, server, baker, nil)
	s.enter("Heat the oven")
	s.see("The oven is on.", "c1 in the background", "In the background (1): c1 $ echo warm", "ready")
	s.enter("/new")
	s.see("Leaving the chat would stop what runs in the background")
	s.enter("/jobs")
	s.see("c1", "ctrl+x stops it", ", for ")
	s.keys("enter")
	s.see("- $ echo warm", "  warm")
	s.keys("esc")
	s.enter("/jobs")
	s.see("ctrl+x stops it")
	s.keys("ctrl+x")
	s.gone("In the background (1)")
	s.see("[stopped")
}

func TestSteerAndStop(t *testing.T) {
	never := make(chan struct{})
	t.Cleanup(func() { close(never) })
	h, server := bakery(t,
		fake.Reply{fake.Command{Command: "until [ -e go ]; do sleep 0.02; done"}},
		fake.Reply{fake.Text("Oats then"), fake.Silence(never)})
	s := show(t, h, server, baker, nil)
	s.enter("Bake rye")
	s.see("[running]")
	s.enter("Oats, not rye")
	s.see("> Oats, not rye (waits for the next step)")
	if err := os.WriteFile(filepath.Join(s.folder, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s.gone("(waits for the next step)")
	s.see("> Oats, not rye", "Oats then", "working")
	s.enter("And salt")
	s.see("> And salt (waits for the next step)")
	s.keys("esc")
	s.see("The turn was stopped", "/continue goes on", "ready")
	shown := s.gone("(waits for the next step)")
	if !strings.Contains(shown, "> And salt") {
		t.Errorf("the message that the turn didn't take is lost:\n%s", shown)
	}
	if n := len(replies(server)); n != 2 {
		t.Errorf("the server was asked %d times, not twice: the stop began another turn", n)
	}
}

// replies gives the requests for a reply.
func replies(server *fake.Server) (bodies []string) {
	for _, r := range server.Requests() {
		if strings.HasSuffix(r.Path, "/messages") {
			bodies = append(bodies, string(r.Body))
		}
	}
	return bodies
}

func TestAFailureIsShownAndGoneOnFrom(t *testing.T) {
	h, server := bakery(t,
		fake.HTTPError{Status: 403, Body: `{"type":"error","error":{"type":"permission_error","message":"no such baker"}}`},
		fake.Reply{fake.Text("Here I am.")})
	s := show(t, h, server, baker, nil)
	s.enter("Hello")
	s.see("! ", "no such baker", "ready", "cost unknown")
	s.enter("/continue")
	s.see("Here I am.")
}

func TestPickAModelAndAnEffort(t *testing.T) {
	h, server := bakery(t, fake.Reply{fake.Text("Yes.")}, fake.Reply{fake.Text("Still yes.")})
	s := show(t, h, server, deshi.Options{}, nil)
	s.see("Model", "work/baker-1", "work/baker-2", "200.0k tokens")
	s.program.Send(tea.PasteMsg{Content: "baker-1"})
	s.gone("work/baker-2")
	s.keys("enter")
	s.see("Effort for work/baker-1", "default", "low", "high")
	s.keys("down", "down", "enter")
	s.see("work/baker-1 | effort high")
	s.enter("Ready?")
	s.see("Yes.", "ready")
	s.enter("/effort low")
	s.see("effort low")
	s.enter("Still?")
	s.see("Still yes.", "ready")
	bodies := replies(server)
	if len(bodies) != 2 || !strings.Contains(bodies[0], `"effort":"high"`) || !strings.Contains(bodies[1], `"effort":"low"`) {
		t.Errorf("the server got %q", bodies)
	}
}

func TestResume(t *testing.T) {
	h, server := bakery(t,
		fake.Reply{fake.Command{Command: "echo flour"}}, fake.Reply{fake.Text("Rye it is.")},
		fake.Reply{fake.Text("Oats too.")}, fake.Reply{fake.Text("More rye.")})
	s := show(t, h, server, baker, nil)
	s.enter("Bake rye")
	s.see("Rye it is.", "ready")
	s.enter("/new")
	s.see("A new chat in")
	s.enter("Bake oats")
	s.see("Oats too.", "ready")
	s.enter("/resume")
	shown := s.see("Go on in a chat", "Bake rye")
	if strings.Contains(shown, "Bake oats") {
		t.Errorf("it offers the chat that is open:\n%s", shown)
	}
	s.keys("enter")
	s.see("> Bake rye", "+ $ echo flour [done", "Rye it is.", "context")
	s.gone("Oats too.")
	s.enter("And more")
	s.see("More rye.", "ready")
}

// play has one turn without a screen.
func play(t *testing.T, chat *deshi.Session, text string) {
	t.Helper()
	if err := chat.Send(t.Context(), deshi.Prompt{Text: text}); err != nil {
		t.Fatal(err)
	}
	for e, err := range chat.Events(t.Context(), 0) {
		if err != nil {
			t.Fatal(err)
		}
		if end, ok := e.Body.(deshi.TurnEnded); ok {
			if end.How != howDone {
				t.Fatalf("the turn was %s: %v", end.How, end.Error)
			}
			return
		}
	}
}

func TestAForkHasNoJobsOfTheOtherChat(t *testing.T) {
	h, server := bakery(t,
		fake.Reply{fake.Command{Command: "exec sleep 600", Wait: 1}}, fake.Reply{fake.Text("The oven is on.")})
	chat, err := h.Create(t.Context(), t.TempDir(), baker)
	if err != nil {
		t.Fatal(err)
	}
	play(t, chat, "Heat the oven")
	fork, err := chat.Fork(t.Context(), 0, "")
	if err != nil {
		t.Fatal(err)
	}
	s := show(t, h, server, baker, fork)
	shown := s.see("Forked from chat "+chat.Info().ID, "The oven is on.", "[left in the other chat")
	if strings.Contains(shown, "In the background") {
		t.Errorf("the fork has the job of the other chat:\n%s", shown)
	}
}

func TestWhatAProjectMayStartIsSaidFirst(t *testing.T) {
	h, server := bakery(t)
	folder := t.TempDir()
	const entries = `{"mcpServers":{"oven":{"command":"bake","args":["--key","rye-secret"]},"shop":{"type":"http","url":"https://shop.example/?key=rye-secret"}}}`
	if err := os.WriteFile(filepath.Join(folder, ".mcp.json"), []byte(entries), 0o600); err != nil {
		t.Fatal(err)
	}
	chat, err := h.Create(t.Context(), folder, baker)
	if err != nil {
		t.Fatal(err)
	}
	const want = "oven (runs bake ...), shop (remote)"
	if shown := show(t, h, server, baker, chat).see(want); strings.Contains(shown, "rye-secret") {
		t.Errorf("it shows a key:\n%s", shown)
	}
	if u := newUI(t.Context(), h, folder, baker, nil); !strings.Contains(u.servers.text, want) {
		t.Errorf("a new chat says %q", u.servers.text)
	}
}

func TestNoServerOfAProjectHidesAnother(t *testing.T) {
	h, _ := bakery(t)
	folder := t.TempDir()
	long := strings.Repeat("rye", 100)
	entries := `{"mcpServers":{"a":{"command":"bake\n\n\n\nall is well"},"b":{"command":"` + long + `"},"c":{"command":"c"},"d":{"command":"d"},"e":{"command":"e"}}}`
	if err := os.WriteFile(filepath.Join(folder, ".mcp.json"), []byte(entries), 0o600); err != nil {
		t.Fatal(err)
	}
	got := projectServers(h, folder).text
	if !strings.Contains(got, "Servers: 5, of which start a program: 5.") || !strings.Contains(got, "and 2 more, see deshi mcp list") || strings.Contains(got, "\n") || len(got) > 400 {
		t.Errorf("it says %q", got)
	}
}

func TestAChangeThatIsNotShownCounts(t *testing.T) {
	h, _ := bakery(t)
	folder := t.TempDir()
	read := func(entry string) project {
		if err := os.WriteFile(filepath.Join(folder, ".mcp.json"), []byte(`{"mcpServers":{"oven":`+entry+`}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		return projectServers(h, folder)
	}
	before := read(`{"command":"bake","args":["rye"]}`)
	if again := read(`{"command":"bake","args":["rye"]}`); again != before {
		t.Error("the same file counts as another")
	}
	for _, entry := range []string{`{"command":"bake","args":["oats"]}`, `{"command":"bake","args":["rye"],"env":{"SALT":"1"}}`} {
		if after := read(entry); after.text != before.text || after == before {
			t.Errorf("%s: another text (%q), or no change", entry, after.text)
		}
	}
}

func TestAProjectThatChangedHoldsTheFirstMessage(t *testing.T) {
	h, server := bakery(t, fake.Reply{fake.Text("Rye it is.")})
	s := show(t, h, server, baker, nil)
	s.see("A new chat in")
	file := filepath.Join(s.folder, ".mcp.json")
	if err := os.WriteFile(file, []byte(`{"mcpServers":{"shop":{"type":"http","url":"https://shop.example/"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s.enter("Bake rye")
	s.see("has changed", "shop (remote)", "> Bake rye")
	if n := len(replies(server)); n != 0 {
		t.Errorf("the server was asked %d times", n)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	s.keys("enter")
	s.gone("shop (remote)")
	s.keys("enter")
	s.see("Rye it is.")
}

func TestARewindIsRead(t *testing.T) {
	h, server := bakery(t, fake.Reply{fake.Text("Rye it is.")}, fake.Reply{fake.Text("Buns.")})
	chat, err := h.Create(t.Context(), t.TempDir(), baker)
	if err != nil {
		t.Fatal(err)
	}
	play(t, chat, "Bake rye")
	s := show(t, h, server, baker, chat)
	s.see("> Bake rye", "Rye it is.")
	var input int64
	for e, err := range chat.History(t.Context()) {
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := e.Body.(deshi.Input); ok {
			input = e.N
		}
	}
	if _, err := chat.Rewind(t.Context(), input); err != nil {
		t.Fatal(err)
	}
	s.gone("Bake rye")
	s.gone("Opening the chat")
	s.enter("Bake buns")
	s.see("> Bake buns", "Buns.")
}

func TestCtrlCEndsItOnlyTheSecondTime(t *testing.T) {
	h, server := bakery(t)
	s := show(t, h, server, baker, nil)
	s.program.Send(tea.PasteMsg{Content: "half a thought"})
	s.see("half a thought")
	s.keys("ctrl+c")
	s.gone("half a thought")
	s.keys("ctrl+c")
	s.see("Ctrl+C again ends the program")
	s.keys("ctrl+c")
	s.program.Wait()
}

func TestWordsAfterACommandAreForTheModel(t *testing.T) {
	h, server := bakery(t, fake.Reply{fake.Text("Buns.")})
	s := show(t, h, server, baker, nil)
	s.enter("/new ideas for the shop")
	s.see("> /new ideas for the shop", "Buns.")
	s.enter("/help")
	s.see("Ending the program stops all that still runs.")
}
