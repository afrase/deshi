package shell

import (
	"cmp"
	"errors"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// gate is what bash runs first. It waits for a line on its input and then
// becomes the command by exec, so the process stays the same. If its input
// ends instead, as it does when this program dies, nothing is run.
//
// It is the bash of the command, as another shell would lose what it doesn't
// know: dash drops exported functions and names like npm.x. The command must
// not see that it was there. So it reads no file and takes no function from
// the environment (--norc, -p), keeps quiet about a locale that is missing,
// leaves a TMOUT alone, which would end its read, and hands on the $_ that
// it was given as $0.
const gate = `TMOUT= read -r _ && _=$0 exec "$@" </dev/null 2>&1`

// gated are the arguments of the bash that waits, for a command in env.
func gated(bash, command string, env []string) []string {
	run := []string{bash, "-c", command}
	// Where these are exported, bash writes its own options into them.
	options := slices.DeleteFunc(slices.Clone(env), func(entry string) bool {
		return !strings.HasPrefix(entry, "SHELLOPTS=") && !strings.HasPrefix(entry, "BASHOPTS=")
	})
	if len(options) > 0 {
		run = slices.Concat([]string{"/usr/bin/env"}, options, run)
	}
	return append([]string{"--norc", "-p", "-c", gate, cmp.Or(lookup(env, "_"), bash)}, run...)
}

// Begin lets the command run. After an error it has not and never will, and
// Drop is still to be called.
func (c *Command) Begin() error {
	c.began = time.Now()
	if _, err := c.gate.WriteString("\n"); err != nil {
		return errors.New("bash ended before the command began")
	}
	_ = c.gate.Close()
	c.watch()
	return nil
}

// Drop ends a command that has not begun, and removes its output file.
func (c *Command) Drop() {
	_ = c.gate.Close()
	_ = unix.Kill(-c.PID, unix.SIGKILL)
	_ = c.cmd.Wait()
	c.out.discard()
}
