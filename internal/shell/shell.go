// Package shell runs one command with bash: it waits for it, leaves it
// running in the background, notices its end and what it left behind, and
// stops it. It knows nothing of chats: when to wait, to stop or to log is
// the caller's to say.
package shell

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// Spec says what to run.
type Spec struct {
	Command string
	Dir     string   // where it runs, an absolute path
	Env     []string // the whole environment; a few variables are added
	Output  string   // the file to make for its output; it must not exist
	Shown   string   // that file as the model is told of it

	// Live gets the output as it is written; nil if nobody looks. The
	// command's goroutine calls it: it must not block or call the Command.
	Live func(Piece)
}

// Piece is some of the output. The next one may start further on: a command
// that writes faster than anyone reads shows only its newest output.
type Piece struct {
	Offset int64
	Data   []byte
}

// Start makes the process of the command, in a session of its own. The command
// itself runs only after Begin, so that the caller can write down first which
// process it is: if this program dies before, it never runs. Either Begin or
// Drop has to follow, and before Begin nothing else may be called. An error
// reads as the end of "could not start: " and holds nothing internal.
func Start(spec Spec) (*Command, error) {
	if strings.ContainsRune(spec.Command, 0) {
		return nil, errors.New("the command has a NUL byte in it")
	}
	if err := checkDir(spec.Dir); err != nil {
		return nil, err
	}
	bash, err := findBash(spec.Env, "/bin/bash")
	if err != nil {
		return nil, err
	}

	out, in, err := newSink(spec.Output)
	if err != nil {
		return nil, fmt.Errorf("its output file could not be made: %s", plain(err))
	}
	wait, gate, err := os.Pipe()
	if err != nil {
		_ = in.Close()
		out.discard()
		return nil, fmt.Errorf("no pipe could be made: %s", plain(err))
	}

	env := environment(spec.Env, spec.Dir)
	cmd := exec.Command(bash, gated(bash, spec.Command, env)...) //nolint:gosec,noctx // running the model's command is the point, and it outlives the call
	cmd.Dir = spec.Dir
	cmd.Env = env
	cmd.Stdin = wait
	cmd.Stdout = in
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}

	err = cmd.Start()
	_ = in.Close()
	_ = wait.Close()
	if err != nil {
		_ = gate.Close()
		out.discard()
		return nil, whyNot(err, spec)
	}
	c := newCommand(spec, cmd, out, gate)
	self, ok := readProcess(c.PID)
	if !ok {
		c.Drop()
		return nil, errors.New("the system's process table can't be read")
	}
	c.Started, c.seen = self.start, self

	return c, nil
}

func checkDir(dir string) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("the folder %q is not an absolute path", dir)
	}
	info, err := os.Stat(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("the folder %s is gone", dir)
	case err != nil:
		return fmt.Errorf("the folder %s can't be opened: %s", dir, plain(err))
	case !info.IsDir():
		return fmt.Errorf("%s is not a folder", dir)
	}
	return nil
}

// whyNot puts a failed start in words.
func whyNot(err error, spec Spec) error {
	// It may have gone since it was looked at.
	if gone := checkDir(spec.Dir); gone != nil {
		return gone
	}
	if errors.Is(err, unix.E2BIG) {
		return fmt.Errorf("the command and its environment are too long for this system (the command is %d bytes)", len(spec.Command))
	}
	return fmt.Errorf("bash could not be run: %s", plain(err))
}

// plain is the system's own words for an error, without the call and path
// that Go puts before them.
func plain(err error) string {
	if number, ok := errors.AsType[syscall.Errno](err); ok {
		return number.Error()
	}
	return err.Error()
}

// findBash looks on the PATH of env, absolute entries only: a relative one
// would find what lies in the caller's folder.
func findBash(env []string, fallback string) (string, error) {
	for _, dir := range filepath.SplitList(lookup(env, "PATH")) {
		path := filepath.Join(dir, "bash")
		if filepath.IsAbs(dir) && executable(path) {
			return path, nil
		}
	}
	if executable(fallback) {
		return fallback, nil
	}
	return "", errors.New("bash was not found on this computer")
}

func executable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && unix.Access(path, unix.X_OK) == nil
}

// environment is env and what suits a command that nobody watches: no
// colours, no editor that waits. A later entry wins over an earlier one.
func environment(env []string, dir string) []string {
	env = append(slices.Clone(env), "PWD="+dir, "TERM=dumb", "NO_COLOR=1", "GIT_EDITOR=true")

	// A program started from the desktop often has no locale, and then many
	// tools garble what isn't ASCII. Only the character type is set: sorting
	// and messages stay as they were. LC_ALL would win anyway.
	set := lookup(env, "LC_CTYPE")
	if set == "" {
		set = lookup(env, "LANG")
	}
	set = strings.ToLower(set)
	if lookup(env, "LC_ALL") == "" && !strings.Contains(set, "utf-8") && !strings.Contains(set, "utf8") {
		locale := "C.UTF-8"
		if runtime.GOOS == "darwin" {
			locale = "en_US.UTF-8" // older versions have no C.UTF-8
		}
		env = append(env, "LC_CTYPE="+locale)
	}

	return env
}

// lookup is the last value of name in env, as the command would see it.
func lookup(env []string, name string) string {
	for _, entry := range slices.Backward(env) {
		if value, ok := strings.CutPrefix(entry, name+"="); ok {
			return value
		}
	}
	return ""
}
