package shell

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// ProgramSpec says which program to run.
type ProgramSpec struct {
	Name string // a name to look for on the PATH of Env, or a path, which may start at Dir
	Args []string
	Dir  string   // where it runs, an absolute path
	Env  []string // the whole environment; a few variables are added

	// Its three files. The caller closes its own copies once it has started.
	Stdin, Stdout, Stderr *os.File
}

// Program is one that the harness talks to as long as it needs it, as a tool
// server. Unlike a command it leaves nothing behind: what it started in its
// session ends with it.
type Program struct {
	pid    int
	cmd    *exec.Cmd
	stops  chan struct{} // holds one word at most
	exited chan struct{}
	gone   chan struct{}
	status status // set before exited is closed
	stuck  []int  // set before gone is closed
}

// StartProgram runs a program in a session of its own. An error says what is
// wrong in words for the user, and names the program if there is none.
func StartProgram(spec ProgramSpec) (*Program, error) {
	if err := checkDir(spec.Dir); err != nil {
		return nil, err
	}
	path, err := findProgram(spec.Env, spec.Dir, spec.Name)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(path, spec.Args...) //nolint:gosec,noctx // the user's own server, and it outlives the call
	cmd.Args[0] = spec.Name
	cmd.Dir = spec.Dir
	cmd.Env = environment(spec.Env, spec.Dir)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = spec.Stdin, spec.Stdout, spec.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("the program %q could not be run: %s", spec.Name, plain(err))
	}
	p := &Program{
		pid:    cmd.Process.Pid,
		cmd:    cmd,
		stops:  make(chan struct{}, 1),
		exited: make(chan struct{}),
		gone:   make(chan struct{}),
		status: status{exit: -1},
	}
	go func() {
		defer func() {
			_ = recover() // its exit code stays unknown, that is all
			close(p.exited)
		}()
		p.status.exit, p.status.signal = waitExit(p.pid)
	}()
	go p.run()

	return p, nil
}

// Exited is closed when the program itself has ended.
func (p *Program) Exited() <-chan struct{} { return p.exited }

// Exit says after Exited how it ended: a code as bash counts it, -1 if it is
// unknown, and the signal's number after a signal.
func (p *Program) Exit() (code, signal int) { return p.status.exit, p.status.signal }

// Gone is closed after Exited, when nothing that it started is left either.
func (p *Program) Gone() <-chan struct{} { return p.gone }

// Stop returns when the program and all in its session have ended. The caller
// has closed its input, so it gets the grace time to end by itself, then as much
// after a polite signal and after a kill. Stop returns the processes that
// could not be ended, and may be called again.
func (p *Program) Stop() []int {
	select {
	case p.stops <- struct{}{}:
	default:
	}
	<-p.gone
	return p.stuck
}

// run looks after the program until nothing of it is left. As with a command,
// it is not reaped before that, so its number stays its own.
func (p *Program) run() {
	defer close(p.gone)
	defer func() { _ = recover() }()
	select {
	case <-p.exited:
	case <-p.stops:
		timer := time.NewTimer(grace)
		defer timer.Stop()
		select {
		case <-p.exited:
		case <-timer.C:
		}
	}
	p.stuck = pidsOf(end(p.members))
	if !slices.Contains(p.stuck, p.pid) {
		<-p.exited
		_ = p.cmd.Wait()
	}
}

func (p *Program) members() ([]process, error) {
	members, err := session(p.pid)
	if err != nil {
		select {
		case <-p.exited:
		default:
			// The program itself is still there, and its group with it.
			return []process{{pid: p.pid, group: p.pid, session: p.pid, live: true}}, nil
		}
	}
	return members, err
}

// findProgram gives the path of a program. A name is looked for on the PATH of
// env, which may be a short one: a program with windows gets no more from the
// system.
func findProgram(env []string, dir, name string) (string, error) {
	switch {
	case name == "":
		return "", errors.New("no program is named")
	case strings.ContainsRune(name, filepath.Separator):
		path := name
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		if _, err := os.Stat(path); err != nil {
			if path != name {
				return "", fmt.Errorf("the program %q was not found in %s", name, dir)
			}
			return "", fmt.Errorf("the program %q was not found", name)
		}
		if !executable(path) {
			return "", fmt.Errorf("%q can't be run as a program", name)
		}
		return path, nil
	}
	for _, folder := range filepath.SplitList(lookup(env, "PATH")) {
		path := filepath.Join(folder, name)
		if filepath.IsAbs(folder) && executable(path) {
			return path, nil
		}
	}
	return "", fmt.Errorf("the program %q was not found in the folders of PATH", name)
}
