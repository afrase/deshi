// Command deshi-tui is deshi with a screen: it shows a chat as it goes on.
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
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/term"

	"github.com/afrase/deshi"
)

const usage = `deshi-tui is deshi with a screen. It uses the connections and chats of deshi.

  deshi-tui [--model CONNECTION/MODEL] [--effort EFFORT] [--folder DIR]
      Starts a chat in the folder DIR, or in the current one. Without a model
      it lets you pick one.

  deshi-tui --resume ID [--model CONNECTION/MODEL] [--effort EFFORT]
      Goes on in the chat ID, in its folder and with its model.

Add a connection with deshi connect add first. /help lists the keys and
commands. Commands that still run when it ends are stopped.

Everything is kept in ~/.deshi, or in the folder that DESHI_HOME names.
DESHI_CATALOG=off does without the public list of models at
https://models.dev, and DESHI_CATALOG=URL names another list.
`

// The exit codes are those of deshi.
const (
	exitFailed      = 1
	exitUsage       = 2
	exitInterrupted = 130
)

// errUsage is a wrong call. What is wrong has been said.
var errUsage = errors.New("see deshi-tui --help")

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	// After the first signal it cleans up. The next one ends it at once.
	context.AfterFunc(ctx, stop)
	// Else a terminal that goes away would end it on the spot and leave its commands
	// running.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

// run does what the arguments say and gives the exit code.
func run(ctx context.Context, args []string, out *os.File, errs io.Writer) int {
	err := start(ctx, args, out, errs)
	switch {
	case err == nil:
		return 0
	case errors.Is(err, flag.ErrHelp):
		_, _ = out.WriteString(usage)
		return 0
	case ctx.Err() != nil:
		say(errs, "deshi-tui: interrupted")
		return exitInterrupted
	}
	say(errs, "deshi-tui: "+err.Error())
	if errors.Is(err, errUsage) {
		return exitUsage
	}
	return exitFailed
}

// say writes a line for people. That nobody reads it is no reason to stop.
func say(w io.Writer, text string) { _, _ = fmt.Fprintln(w, plain(text)) }

func wrong(what string) error { return fmt.Errorf("%s: %w", what, errUsage) }

// request is what the flags say.
type request struct {
	folder, resume string

	options deshi.Options
}

func parse(args []string) (request, error) {
	var r request
	var model string
	flags := flag.NewFlagSet("deshi-tui", flag.ContinueOnError)
	flags.SetOutput(io.Discard) // the error says it
	flags.StringVar(&model, "model", "", "")
	flags.StringVar(&r.options.Effort, "effort", "", "")
	flags.StringVar(&r.folder, "folder", "", "")
	flags.StringVar(&r.resume, "resume", "", "")
	err := flags.Parse(args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		return r, err
	case err != nil:
		return r, wrong(err.Error())
	case flags.NArg() > 0:
		return r, wrong(fmt.Sprintf("%q is one argument too many", flags.Arg(0)))
	case r.resume != "" && r.folder != "":
		return r, wrong("a chat stays in its folder, so --resume and --folder don't go together")
	}
	if model != "" {
		var ok bool
		if r.options.Connection, r.options.Model, ok = splitModel(model); !ok {
			return r, wrong(fmt.Sprintf("the model is given as CONNECTION/MODEL, not as %q", model))
		}
	}
	r.folder, err = filepath.Abs(r.folder) // "" is the current one
	return r, err
}

func splitModel(name string) (connection, model string, ok bool) {
	connection, model, _ = strings.Cut(name, "/")
	return connection, model, connection != "" && model != ""
}

func start(ctx context.Context, args []string, out *os.File, errs io.Writer) (err error) {
	r, err := parse(args)
	if err != nil {
		return err
	}
	if !term.IsTerminal(out.Fd()) {
		return errors.New("it needs a terminal. For a script there is deshi -p")
	}
	harness, err := newHarness()
	if err != nil {
		return err
	}
	defer func() {
		// Also after a signal, which has ended ctx.
		within, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		err = errors.Join(err, harness.Close(within))
	}()
	chat, err := r.chat(ctx, harness)
	if err != nil {
		return err
	}
	screen := newUI(ctx, harness, r.folder, r.options, chat)
	_, err = tea.NewProgram(screen, tea.WithContext(ctx), tea.WithOutput(out), tea.WithoutSignalHandler()).Run()
	if screen.chat != nil {
		say(errs, "To go on in this chat: deshi-tui --resume "+screen.chat.Info().ID)
	}
	return err
}

// chat opens the one to go on in, nil for a new one. That is made with its first
// message, so that a look at the screen leaves no empty chat behind.
func (r request) chat(ctx context.Context, h *deshi.Harness) (*deshi.Session, error) {
	if r.resume == "" {
		return nil, nil //nolint:nilnil // no chat is no error
	}
	chat, err := h.Open(ctx, r.resume)
	if err != nil {
		return nil, err
	}
	o := chat.Options()
	if r.options.Model != "" {
		o = deshi.Options{Connection: r.options.Connection, Model: r.options.Model}
	}
	if r.options.Effort != "" {
		o.Effort = r.options.Effort
	}
	if o != chat.Options() {
		err = chat.SetOptions(ctx, o)
	}
	return chat, err
}

// newHarness opens what is kept, in the same place as deshi. The rest is the
// library's own choice, also what a new chat tells the model.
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
	config := deshi.Config{Home: home, Program: "deshi TUI", Catalog: deshi.ModelsDev}
	switch list := os.Getenv("DESHI_CATALOG"); list {
	case "":
	case "off":
		config.Catalog = ""
	default:
		config.Catalog = list
	}
	return deshi.New(config)
}
