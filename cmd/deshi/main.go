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

const usage = `deshi is a small coding agent. It works with a shell, and with the tools
of the MCP servers that you give it.

  deshi [--model CONNECTION/MODEL] [--effort EFFORT] [--folder DIR]
        [--prompt FILE] [--resume ID]
      Opens an interactive chat. Without --model, pick one on screen. Use
      /help for keys and commands. With --resume, continue a saved chat.
      Quitting stops running commands. Use -p instead for scripts.

  deshi connect add NAME --url URL [--key-env VARIABLE]
        [--api responses|messages|chat|auto] [--cache 5m|1h|auto]
      Adds a connection to a server, or changes the one of that name. It asks
      for the key without showing it and keeps it in the system's key store;
      with --key-env it takes the key from that variable each time instead.
      Then it asks the server for its models. Which API each of them is asked
      over is found out by itself; --api names the one for all of them. That
      stays when the connection is changed, until --api auto. --cache says for
      how long the server is asked to cache a chat. Use 5m or 1h on Responses
      or Chat Completions only if the gateway accepts cache_control.

  deshi connect model CONNECTION/MODEL --api responses|messages|chat|auto
      Names the API for one model, for a server that answers over another one
      and loses something. With auto it is found out again.

  deshi chatgpt login [NAME]
      Signs you in to ChatGPT in the browser, so that chats use your plan in
      place of a key, and makes the connection NAME for it, or chatgpt. The
      browser has to be on this machine.

  deshi chatgpt logout [NAME]
      Ends that, here and at OpenAI. The connection stays.

  deshi chatgpt status [NAME]
      Prints who is signed in, without asking a server.

  deshi models [CONNECTION]
      Prints what is known of each model, of one connection or of all, without
      asking a server: the API it is asked over, the efforts it takes and its
      window, and who said so.

  deshi usage [ID]
      Print JSON totals by folder and provider, or every turn and request
      of one chat.

  deshi capabilities ID
  deshi context ID [--at RECORD] [--text]
      Print the retained context and estimated token counts as JSON.
      Include private message and tool text only with --text.

  deshi prompt
      Prints the text that a new chat begins with, to change it for --prompt.

  deshi mcp list
      Prints the MCP servers that a chat in the current folder can use: yours
      in ~/.deshi/mcp.json, and those of the project in its .mcp.json. It
      starts none of them.

  deshi mcp check [NAME]
      Starts them, or the one of that name, and prints for each how many tools
      it has or what is wrong. Chats know the tools from then on.

  deshi mcp login NAME
      Signs you in to a server that wants it, in the browser. The browser has to
      be on this machine. What comes of it is kept in the system's key store.

  deshi mcp logout NAME
      Forgets that, and tells the server.

  deshi skills
      Prints the skills for the current folder: those of the project, in
      .agents/skills from here up to the top of the repository, and
      yours in ~/.agents/skills.

  deshi skills off NAME
  deshi skills on NAME
      Turns every skill of that name off for you, or on again, in all folders.
      That is kept in ~/.deshi, and no skill's file is changed.

  deshi -p PROMPT --model CONNECTION/MODEL [--effort EFFORT] [--folder DIR]
        [--prompt FILE] [--resume ID] [--json]
      Works on PROMPT in the folder DIR, or in the current one, and prints the
      last reply. With --resume it goes on in the chat ID, in its folder and
      with its model. With --json it prints every event, one to a line. The
      new chat begins with the text in FILE instead of deshi's own. A PROMPT
      that begins with /NAME gives the model the skill of that name.
      Commands that still run at the end are stopped.

Everything is kept in ~/.deshi, or in the folder that DESHI_HOME names.
What a server leaves out of its list of models comes from the public one at
https://models.dev, which connect add fetches at most once a day.
DESHI_CATALOG=off turns that off, and DESHI_CATALOG=URL names another list.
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
	if len(args) == 0 {
		return prompt(ctx, args, std)
	}
	switch {
	case args[0] == "usage" || args[0] == "context" || args[0] == "capabilities":
		return inspect(ctx, args, std)
	case args[0] == "models":
		return printModels(args[1:], std)
	case args[0] == "chatgpt":
		return chatGPT(ctx, args[1:], std)
	case args[0] == "mcp":
		return mcpServers(ctx, args[1:], std)
	case args[0] == "skills":
		return skills(args[1:], std)
	case args[0] != "connect" && args[0] != "prompt":
		return prompt(ctx, args, std)
	case args[0] == "prompt" && len(args) == 1:
		_, err := fmt.Fprintln(std.out, deshi.DefaultPrompt())
		return err
	case args[0] == "prompt":
		return wrong("prompt takes nothing after it: a prompt to work on comes after -p")
	case len(args) > 1 && args[1] == "add":
		return addConnection(ctx, args[2:], std)
	case len(args) > 1 && args[1] == "model":
		return setModel(args[2:], std)
	default:
		return wrong("after connect comes add or model")
	}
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

// newHarness opens what is kept. text is what new chats begin with, "" for deshi's
// own.
func newHarness(text string) (*deshi.Harness, error) {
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
	config := deshi.Config{Home: home, Program: "deshi CLI", Catalog: deshi.ModelsDev, HTTP: web, Cache: deshi.CacheMinutes}
	switch list := os.Getenv("DESHI_CATALOG"); list {
	case "":
	case "off":
		config.Catalog = ""
	default:
		config.Catalog = list
	}
	if text != "" {
		config.Prompt = func() string { return text }
	}
	return deshi.New(config)
}
