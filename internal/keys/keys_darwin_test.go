package keys

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeFolder names the variable that makes this test program play macOS's
// two tools, with a keychain in that folder.
const fakeFolder = "DESHI_FAKE_KEYCHAIN"

func TestMain(m *testing.M) {
	if folder := os.Getenv(fakeFolder); folder != "" {
		os.Exit(playTool(fake(folder), os.Args[1:]))
	}
	m.Run()
}

// fake is a folder with the items, each as service, account and value, the
// arguments of each run, and the files that say what goes wrong.
type fake string

func newFake(t *testing.T) fake {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tool, script := securityTool, scriptTool
	t.Cleanup(func() { securityTool, scriptTool = tool, script })
	securityTool, scriptTool = self, self
	folder := t.TempDir()
	t.Setenv(fakeFolder, folder)
	t.Setenv("GORACE", "atexit_sleep_ms=0") // else each run ends a second late
	return fake(folder)
}

func (f fake) path(name string) string { return filepath.Join(string(f), name) }

func (f fake) has(name string) bool {
	_, err := os.Stat(f.path(name))
	return err == nil
}

func (f fake) put(t *testing.T, name, text string) {
	t.Helper()
	if err := os.WriteFile(f.path(name), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f fake) lock(t *testing.T) { t.Helper(); f.put(t, "status", "0 6") }
func (f fake) hang(t *testing.T) { t.Helper(); f.put(t, "hang", "") }

func (f fake) runs() string {
	runs, _ := os.ReadFile(f.path("runs"))
	return string(runs)
}

func (f fake) reads(t *testing.T) int {
	t.Helper()
	return strings.Count(f.runs(), "find-generic-password")
}

type item struct{ Service, Account, Value string }

func (f fake) items() (items []item) {
	data, _ := os.ReadFile(f.path("items"))
	_ = json.Unmarshal(data, &items)
	return items
}

func playTool(f fake, args []string) int {
	runs, err := os.OpenFile(f.path("runs"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	_, _ = fmt.Fprintln(runs, strings.Join(args, " "))
	_ = runs.Close()
	if f.has("hang") {
		time.Sleep(time.Hour) // until it is killed
	}
	if args[0] == "-l" {
		state, err := os.ReadFile(f.path("status"))
		if err != nil {
			state = []byte("0 7")
		}
		_, _ = fmt.Fprintln(os.Stdout, string(state))
		return 0
	}
	if code, err := os.ReadFile(f.path("exit")); err == nil {
		var n int
		_, _ = fmt.Sscan(string(code), &n)
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		_, _ = fmt.Fprintln(os.Stdout, line)
		fmt.Fprintln(os.Stderr, line)
		return n
	}
	return runSecurity(f, args)
}

// runSecurity is one good run of the security tool.
func runSecurity(f fake, args []string) int {
	if args[0] == "-i" {
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		args = splitLine(line)
	}
	value := func(flag string) string { return args[slices.Index(args, flag)+1] }
	items := f.items()
	at := slices.IndexFunc(items, func(i item) bool { return i.Service == value("-s") && i.Account == value("-a") })
	if at < 0 && args[0] != "add-generic-password" {
		return 44
	}
	switch args[0] {
	case "find-generic-password":
		_, _ = fmt.Fprintln(os.Stdout, items[at].Value)
		return 0
	case "delete-generic-password":
		items = slices.Delete(items, at, at+1)
	case "add-generic-password":
		if at >= 0 {
			items = slices.Delete(items, at, at+1)
		}
		items = append(items, item{value("-s"), value("-a"), value("-w")})
	default:
		return 1
	}
	data, _ := json.Marshal(items)
	if err := os.WriteFile(f.path("items"), data, 0o600); err != nil {
		panic(err)
	}
	return 0
}

// splitLine undoes commandLine.
func splitLine(line string) []string {
	var args []string
	var arg strings.Builder
	inside, escaped := false, false
	for _, r := range line {
		switch {
		case escaped:
			arg.WriteRune(r)
			escaped = false
		case r == '\\':
			escaped = true
		case r == '"' && inside:
			args = append(args, arg.String())
			arg.Reset()
			inside = false
		case r == '"':
			inside = true
		case inside:
			arg.WriteRune(r)
		}
	}
	return args
}

// The key is in no argument, where every program could see it, and in no
// error, whatever the tool prints.
func TestKeyStaysInside(t *testing.T) {
	f := newFake(t)
	s := New()
	mustSet(t, s, "bakery", madeUp)
	stored := f.items()[0].Value
	hidden := func(text string) {
		t.Helper()
		if strings.Contains(text, madeUp) || strings.Contains(text, strings.TrimPrefix(stored, encoded)) {
			t.Errorf("the key is in %q", text)
		}
	}
	if _, err := New().Get(t.Context(), "bakery"); err != nil {
		t.Fatal(err)
	}
	for code, want := range map[string]error{"1": nil, "36": ErrLocked, "45": nil, "51": ErrLocked, "128": ErrLocked} {
		f.put(t, "exit", code)
		for name, err := range map[string]error{
			"set":    s.Set(t.Context(), "bakery", []byte(madeUp)),
			"get":    errorOf(New().Get(t.Context(), "bakery")),
			"delete": s.Delete(t.Context(), "bakery"),
		} {
			if err == nil || want != nil && !errors.Is(err, want) {
				t.Errorf("%s with exit %s: %v", name, code, err)
				continue
			}
			hidden(fmt.Sprintf("%v %+v", err, err))
		}
	}
	if err := s.Set(t.Context(), "bakery", []byte(strings.Repeat(madeUp, 4000))); err == nil || !strings.Contains(err.Error(), "too long") {
		t.Errorf("a key that is too long: %.200v", err)
	} else {
		hidden(err.Error())
	}
	hidden(f.runs())
}

func errorOf(_ []byte, err error) error { return err }

// The tool can fail and exit 0. Then the key is not called saved.
func TestSetReadsBack(t *testing.T) {
	f := newFake(t)
	f.put(t, "exit", "0")
	if err := New().Set(t.Context(), "bakery", []byte(madeUp)); err == nil {
		t.Error("a key that was not kept was called saved")
	}
}

// With no keychain to use, or a locked one, the security tool would open a
// window. So it isn't run.
func TestToolNotRun(t *testing.T) {
	for _, status := range []string{"0 6", "-25307 0"} {
		f := newFake(t)
		f.put(t, "status", status)
		if _, err := New().Get(t.Context(), "bakery"); err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v", status, err)
		}
		if err := New().Set(t.Context(), "bakery", []byte(madeUp)); err == nil {
			t.Errorf("%s: a key was saved", status)
		}
		if strings.Contains(f.runs(), "generic-password") || strings.Contains(f.runs(), "-i") {
			t.Errorf("%s: the tool ran: %s", status, f.runs())
		}
	}
}

// macOS's own tool splits a line back into what it was made of. An unknown
// command touches no keychain, and its name is printed as it was read.
func TestCommandLine(t *testing.T) {
	for _, arg := range []string{`rye "bread"`, `back\slash\`, "it's", "Bäckerei", "  spaces  ", "$HOME `ls`"} {
		line, err := commandLine(arg)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("/usr/bin/security", "-i")
		cmd.Stdin = bytes.NewReader(line)
		out, _ := cmd.CombinedOutput()
		if want := `unknown command "` + arg + `"`; !strings.Contains(string(out), want) {
			t.Errorf("%q: %s", arg, out)
		}
	}
	for _, arg := range []string{"a\nb", "a\x00b", "\xff"} {
		if _, err := commandLine(arg); err == nil {
			t.Errorf("%q was taken", arg)
		}
	}
	longest := strings.Repeat("x", maxLine-3) // two quotes and the newline
	if line, err := commandLine(longest); err != nil || len(line) != maxLine {
		t.Errorf("the longest line: %d bytes, %v", len(line), err)
	}
	if _, err := commandLine(longest + "x"); err == nil {
		t.Error("a line that is too long was taken")
	}
}
