package shell

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// output collects what Live gives and wakes who waits for the word ready in it.
type output struct {
	mu     sync.Mutex
	pieces []Piece
	all    []byte
	more   chan struct{}
}

func newOutput() *output { return &output{more: make(chan struct{}, 1)} }

func (o *output) add(p Piece) {
	o.mu.Lock()
	o.pieces = append(o.pieces, p)
	o.all = append(o.all, p.Data...)
	o.mu.Unlock()
	select {
	case o.more <- struct{}{}:
	default:
	}
}

func (o *output) waitReady(t *testing.T) {
	t.Helper()
	timeout := time.After(30 * time.Second)
	for {
		o.mu.Lock()
		found := bytes.Contains(o.all, []byte("ready"))
		o.mu.Unlock()
		if found {
			return
		}
		select {
		case <-o.more:
		case <-timeout:
			t.Fatal("the command never wrote ready")
		}
	}
}

func testSpec(t *testing.T, command string) Spec {
	t.Helper()
	return Spec{
		Command: command,
		Dir:     t.TempDir(),
		Env:     []string{"PATH=" + os.Getenv("PATH"), mark},
		Output:  filepath.Join(t.TempDir(), "c1.txt"),
		Shown:   "$DESHI_CHAT/out/c1.txt",
	}
}

func startSpec(t *testing.T, spec Spec) *Command {
	t.Helper()
	c, err := Start(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Begin(); err != nil {
		c.Drop()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c.Stop()
		waitClosed(t, c.Gone())
	})
	return c
}

func start(t *testing.T, command string) (*Command, *output) {
	t.Helper()
	spec, out := testSpec(t, command), newOutput()
	spec.Live = out.add
	return startSpec(t, spec), out
}

func waitClosed(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(30 * time.Second):
		t.Fatal("nothing happened for 30 s")
	}
}

func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// wait waits for the end and gives the output without the last line.
func (c *Command) wait(t *testing.T) (Result, string) {
	t.Helper()
	waitClosed(t, c.Done())
	r := c.Wait(context.Background(), 0)
	text := c.text(r)
	return r, text[:strings.LastIndexByte(text, '[')]
}

func (c *Command) text(r Result) string {
	return Text(c.spec.Output, c.spec.Shown, c.LastLine(r), MaxText)
}

// setVar changes a package variable for one test.
func setVar[T any](t *testing.T, v *T, to T) {
	t.Helper()
	old := *v
	*v = to
	t.Cleanup(func() { *v = old })
}

func TestRun(t *testing.T) {
	tests := []struct {
		name, command string
		exit, signal  int
		out           string
	}{
		{"both streams, in order", "echo flour; echo no yeast >&2; echo salt", 0, 0, "flour\nno yeast\nsalt\n"},
		// On Linux these names open anew what stands behind them.
		{"output by name", "echo flour; echo no yeast > /dev/stderr; echo rye > /dev/stdout; echo salt | tee /dev/stderr >/dev/null", 0, 0, "flour\nno yeast\nrye\nsalt\n"},
		{"exit code", "exit 7", 7, 0, ""},
		{"high exit code", "exit 200", 200, 0, ""},
		{"signal", "kill -9 $$", 137, 9, ""},
		{"no input", "cat; read x || echo none", 0, 0, "none\n"},
		{"not found", "bake-a-cake 2>/dev/null", 127, 0, ""},
		{"NUL and bad UTF-8", `printf 'a\0b\377c'`, 0, 0, "a\uFFFDb\uFFFDc\n"},
		{"environment", `echo "$BAKERY $TERM $NO_COLOR $GIT_EDITOR"`, 0, 0, "open dumb 1 true\n"},
		// ssh and sudo ask on the terminal, and there is none.
		{"password", "{ read -r x < /dev/tty; } 2>/dev/null && echo asked || echo refused", 0, 0, "refused\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := start(t, tt.command)
			r, out := c.wait(t)
			if r.How != Ended || r.Exit != tt.exit || r.Signal != tt.signal || len(r.Groups) > 0 {
				t.Errorf("result %+v", r)
			}
			if out != tt.out {
				t.Errorf("output %q, want %q", out, tt.out)
			}
			waitClosed(t, c.Gone())
			if _, ok := readProcess(c.PID); ok {
				t.Error("the shell was not reaped")
			}
		})
	}
}

// A folder reached through a link keeps the name it was given.
func TestFolderName(t *testing.T) {
	spec := testSpec(t, "pwd")
	link := filepath.Join(t.TempDir(), "garden")
	if err := os.Symlink(spec.Dir, link); err != nil {
		t.Fatal(err)
	}
	spec.Dir = link
	if _, out := startSpec(t, spec).wait(t); out != link+"\n" {
		t.Errorf("pwd says %q, want %q", out, link)
	}
}

func TestCannotStart(t *testing.T) {
	file := filepath.Join(t.TempDir(), "bread.txt")
	if err := os.WriteFile(file, []byte("rye"), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		change func(*Spec)
		want   string
	}{
		{"folder gone", func(s *Spec) { s.Dir = "/no/such/bakery" }, "the folder /no/such/bakery is gone"},
		{"folder is a file", func(s *Spec) { s.Dir = file }, file + " is not a folder"},
		{"folder not absolute", func(s *Spec) { s.Dir = "garden" }, `the folder "garden" is not an absolute path`},
		{"NUL", func(s *Spec) { s.Command = "echo a\x00b" }, "the command has a NUL byte in it"},
		{"too long", func(s *Spec) { s.Command = "true " + strings.Repeat("x", 3<<20) }, "too long for this system"},
		{"output exists", func(s *Spec) { s.Output = file }, "its output file could not be made: file exists"},
		{"no folder for the output", func(s *Spec) { s.Output = "/no/such/c1.txt" }, "its output file could not be made: no such file"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := testSpec(t, "echo hi")
			tt.change(&spec)
			_, err := Start(spec)
			if err == nil || !strings.Contains(err.Error(), tt.want) || strings.Contains(err.Error(), "fork") {
				t.Fatalf("error %v, want %q", err, tt.want)
			}
			if _, err := os.Stat(spec.Output); spec.Output != file && !errors.Is(err, os.ErrNotExist) {
				t.Errorf("an output file was left: %v", err)
			}
		})
	}
	if got, _ := os.ReadFile(file); string(got) != "rye" {
		t.Errorf("an old file was changed to %q", got)
	}
}

func TestFindBash(t *testing.T) {
	dir := t.TempDir()
	good, plainFile := filepath.Join(dir, "good"), filepath.Join(dir, "plain")
	for _, d := range []string{good, plainFile} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	bash := filepath.Join(good, "bash")
	if err := os.WriteFile(bash, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plainFile, "bash"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)

	path := func(dirs ...string) []string { return []string{"PATH=/old", "PATH=" + strings.Join(dirs, ":")} }
	if got, err := findBash(path("", "good", plainFile, good), "/none"); got != bash || err != nil {
		t.Errorf("found %q, %v", got, err)
	}
	if got, err := findBash(path("good"), bash); got != bash || err != nil {
		t.Errorf("the fallback gave %q, %v", got, err)
	}
	if _, err := findBash(path("good"), "/none"); err == nil || err.Error() != "bash was not found on this computer" {
		t.Errorf("error %v", err)
	}
}

func TestLocale(t *testing.T) {
	tests := []struct {
		env []string
		add bool
	}{
		{nil, true},
		{[]string{"LANG=C"}, true},
		{[]string{"LANG=ja_JP.UTF-8"}, false},
		{[]string{"LANG=C", "LC_CTYPE=en_GB.utf8"}, false},
		{[]string{"LANG=en_GB.UTF-8", "LC_CTYPE=C"}, true},
		{[]string{"LC_ALL=C"}, false},
	}
	for _, tt := range tests {
		env := environment(tt.env, "/")
		if got := slices.ContainsFunc(env[len(tt.env):], func(s string) bool { return strings.HasPrefix(s, "LC_CTYPE=") }); got != tt.add {
			t.Errorf("%v: a locale was added: %v", tt.env, got)
		}
	}
}

func mkdir(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}
