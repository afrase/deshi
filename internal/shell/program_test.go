package shell

import (
	"bufio"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// talk is a program under test with the test's ends of its files.
type talk struct {
	*Program

	in  *os.File
	out *bufio.Reader
}

// startProgram runs a script of bash as a program.
func startProgram(t *testing.T, script string) *talk {
	t.Helper()
	stdin, in, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	out, stdout, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	p, err := StartProgram(ProgramSpec{
		Name: "bash", Args: []string{"-c", script}, Dir: t.TempDir(),
		Env:   []string{"PATH=" + os.Getenv("PATH"), "LOAF=rye"},
		Stdin: stdin, Stdout: stdout, Stderr: stdout,
	})
	_ = stdin.Close()
	_ = stdout.Close()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = in.Close()
		p.Stop()
		_ = out.Close()
	})
	return &talk{p, in, bufio.NewReader(out)}
}

func (p *talk) line(t *testing.T) string {
	t.Helper()
	line, err := p.out.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(line)
}

func within(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal(what)
	}
}

func TestProgramEndsWithItsInput(t *testing.T) {
	p := startProgram(t, `read line; echo "$LOAF $line"; cat; exit 4`)
	if _, err := p.in.WriteString("bread\n"); err != nil {
		t.Fatal(err)
	}
	if got := p.line(t); got != "rye bread" {
		t.Errorf("it said %q", got)
	}
	_ = p.in.Close()
	if stuck := p.Stop(); len(stuck) > 0 {
		t.Errorf("left: %v", stuck)
	}
	if code, signal := p.Exit(); code != 4 || signal != 0 {
		t.Errorf("exit %d, signal %d", code, signal)
	}
	p.Stop() // and once more
}

// The system tells of more bits than a shell shows.
func TestProgramWithANegativeExitCode(t *testing.T) {
	p := startProgram(t, `exec perl -MPOSIX -e 'POSIX::_exit(-2)'`)
	within(t, p.Exited(), "the program never ended")
	if code, signal := p.Exit(); code != 254 || signal != 0 {
		t.Errorf("exit %d, signal %d", code, signal)
	}
}

func TestProgramTakesItsChildrenWithIt(t *testing.T) {
	// One child has a group of its own, as npx and others make them.
	p := startProgram(t, `set -m; sleep 60 </dev/null >/dev/null 2>&1 & echo $!; read line; exit 0`)
	child, err := strconv.Atoi(p.line(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.Kill(child, 0); err != nil {
		t.Fatal("the child never ran:", err)
	}
	_, _ = p.in.WriteString("go\n")
	within(t, p.Gone(), "the program never ended")
	if q, ok := readProcess(child); ok && q.live {
		t.Error("its child lives on")
	}
}

func TestProgramThatIgnoresAll(t *testing.T) {
	old := grace
	grace = 50 * time.Millisecond
	t.Cleanup(func() { grace = old })
	p := startProgram(t, `trap "" TERM; echo ready; while :; do sleep 0.1; done`)
	p.line(t)
	_ = p.in.Close()
	if stuck := p.Stop(); len(stuck) > 0 {
		t.Errorf("left: %v", stuck)
	}
	if _, signal := p.Exit(); signal != int(unix.SIGKILL) {
		t.Errorf("signal %d", signal)
	}
}

func TestProgramNotFound(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "oven"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "recipe"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, path, found, wrong string }{
		{name: "oven", path: "/nowhere:" + dir, found: filepath.Join(dir, "oven")},
		{name: "./oven", found: filepath.Join(dir, "oven")},
		{name: "oven", path: "/usr/bin:/bin", wrong: `the program "oven" was not found in the folders of PATH`},
		{name: "oven", path: ".", wrong: `the program "oven" was not found in the folders of PATH`},
		{name: "recipe", path: dir, wrong: `the program "recipe" was not found in the folders of PATH`},
		{name: "./bakery", wrong: `the program "./bakery" was not found in ` + dir},
		{name: "/no/bakery", wrong: `the program "/no/bakery" was not found`},
		{name: "./recipe", wrong: `"./recipe" can't be run as a program`},
		{wrong: "no program is named"},
	} {
		found, err := findProgram([]string{"PATH=" + c.path}, dir, c.name)
		if found != c.found || (err != nil || c.wrong != "") && (err == nil || err.Error() != c.wrong) {
			t.Errorf("%q on %q: %q, %v", c.name, c.path, found, err)
		}
	}
	if _, err := StartProgram(ProgramSpec{Name: "oven", Dir: "/nowhere at all"}); err == nil || !strings.Contains(err.Error(), "is gone") {
		t.Error("a folder that is gone:", err)
	}
	if slices.Contains(os.Environ(), "LOAF=rye") {
		t.Error("the program's variable is the test's now")
	}
}
