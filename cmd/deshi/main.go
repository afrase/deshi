// Command deshi is a small coding agent for the terminal.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"unicode"

	"github.com/afrase/deshi"
)

const usage = `deshi is a small coding agent. It has one tool, a shell.

  deshi connect add NAME --url URL [--key-env VARIABLE]
        [--api responses|messages]
      Adds a connection to a server, or changes the one of that name. It asks
      for the key without showing it and keeps it in the system's key store;
      with --key-env it takes the key from that variable each time instead.
      Then it asks the server for its models. Which API each of them is asked
      over is found out by itself; --api names the one for all of them.

  deshi -p PROMPT --model CONNECTION/MODEL [--effort EFFORT] [--folder DIR]
        [--resume ID] [--json]
      Works on PROMPT in the folder DIR, or in the current one, and prints the
      last reply. With --resume it goes on in the chat ID, in its folder and
      with its model. With --json it prints every event, one to a line.
      Commands that still run at the end are stopped.

Everything is kept in ~/.deshi, or in the folder that DESHI_HOME names.
It ends with 0 if all went well, 1 if not, 2 if it was called in a wrong way
and 130 if it was interrupted.
`

// The exit codes.
const (
	exitFailed      = 1
	exitUsage       = 2
	exitInterrupted = 130
)

// errUsage is a wrong call. What is wrong has been said.
var errUsage = errors.New("see deshi --help")

// streams are where a command reads and writes.
type streams struct {
	in       *os.File
	out, err io.Writer
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	// After the first signal it cleans up. The next one ends it at once.
	context.AfterFunc(ctx, stop)
	// Else a reader that goes away, as in deshi ... | head, would end it on the
	// spot and leave its commands running. So the write fails instead.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	os.Exit(run(ctx, os.Args[1:], streams{os.Stdin, os.Stdout, os.Stderr}))
}

// run does what the arguments say and gives the exit code.
func run(ctx context.Context, args []string, std streams) int {
	err := command(ctx, args, std)
	switch {
	case err == nil:
		return 0
	case errors.Is(err, flag.ErrHelp):
		_, _ = io.WriteString(std.out, usage)
		return 0
	case ctx.Err() != nil:
		say(std.err, "deshi: interrupted")
		return exitInterrupted
	}
	say(std.err, "deshi: "+err.Error())
	if errors.Is(err, errUsage) {
		return exitUsage
	}
	return exitFailed
}

func command(ctx context.Context, args []string, std streams) error {
	if len(args) > 0 && args[0] == "connect" {
		if len(args) < 2 || args[1] != "add" {
			return wrong("after connect comes add")
		}
		return addConnection(ctx, args[2:], std)
	}
	return prompt(ctx, args, std)
}

// parse reads flags. All else that is wrong with a call is for wrong.
func parse(flags *flag.FlagSet, args []string) error {
	flags.SetOutput(io.Discard) // the error says it
	err := flags.Parse(args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		return err
	case err != nil:
		return wrong(err.Error())
	case flags.NArg() > 0:
		return wrong(fmt.Sprintf("%q is one argument too many", flags.Arg(0)))
	}
	return nil
}

func wrong(what string) error { return fmt.Errorf("%s: %w", what, errUsage) }

// say writes a line for people. That nobody reads it is no reason to stop.
func say(w io.Writer, line string) { _, _ = fmt.Fprintln(w, plain(line)) }

// plain is text without what a terminal would obey instead of show. A
// reply, a command and a server's error may hold anything.
func plain(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text)
}

func newHarness() (*deshi.Harness, error) {
	home := os.Getenv("DESHI_HOME")
	if home == "" {
		user, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		home = filepath.Join(user, ".deshi")
	}
	home, err := filepath.Abs(home)
	if err != nil {
		return nil, err
	}
	return deshi.New(deshi.Config{Home: home, Program: "deshi CLI"})
}
