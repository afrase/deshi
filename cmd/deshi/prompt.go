package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/afrase/deshi"
	"github.com/afrase/deshi/cmd/internal/chat"
	"github.com/afrase/deshi/cmd/internal/tui"
)

// request is what the flags of a prompt say.
type request struct {
	prompt, folder, resume, text string
	options                      deshi.Options
	json                         bool
}

func (r *request) parse(args []string, std streams) error {
	var model string
	interactive := true
	flags := flag.NewFlagSet("deshi", flag.ContinueOnError)
	flags.Func("p", "", func(text string) error {
		interactive, r.prompt = false, text
		return nil
	})
	flags.StringVar(&model, "model", "", "")
	flags.StringVar(&r.options.Effort, "effort", "", "")
	flags.StringVar(&r.folder, "folder", "", "")
	flags.StringVar(&r.resume, "resume", "", "")
	flags.StringVar(&r.text, "prompt", "", "")
	flags.BoolVar(&r.json, "json", false, "")
	if err := parse(flags, args); err != nil {
		return err
	}
	switch {
	case (!interactive || r.json) && strings.TrimSpace(r.prompt) == "":
		return wrong("it needs a prompt: -p PROMPT")
	case r.resume != "" && r.folder != "":
		return wrong("a chat stays in its folder, so --resume and --folder don't go together")
	case r.resume != "" && r.text != "":
		return wrong("a chat keeps the text it began with, so --resume and --prompt don't go together")
	}
	if model != "" {
		var ok bool
		r.options.Connection, r.options.Model, ok = chat.SplitModel(model)
		if !ok {
			return wrong(fmt.Sprintf("the model is given as CONNECTION/MODEL, not as %q", model))
		}
	}
	if interactive && (!isTerminal(std.in) || !isTerminal(std.out)) {
		return wrong("interactive chat needs a terminal; use -p PROMPT for scripts")
	}
	if interactive || r.resume == "" {
		folder, err := filepath.Abs(r.folder) // "" is the current folder
		if err != nil {
			return err
		}
		r.folder = folder
	}
	return nil
}

func prompt(ctx context.Context, args []string, std streams) (err error) {
	var r request
	if err := r.parse(args, std); err != nil {
		return err
	}
	text, err := firstText(r.text)
	if err != nil {
		return err
	}
	harness, err := newHarness(text)
	if err != nil {
		return err
	}
	defer func() {
		// Also after an interrupt, which has ended ctx.
		within, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		err = errors.Join(err, harness.Close(within))
	}()
	session, err := r.session(ctx, harness)
	if err != nil {
		return err
	}
	if r.prompt == "" {
		id, err := tui.Run(ctx, std.in, std.out, harness, r.folder, r.options, session)
		if id != "" {
			say(std.err, "To go on in this chat: deshi --resume "+id)
		}
		return err
	}
	say(std.err, "Chat "+session.Info().ID)
	return r.play(ctx, session, std)
}

// firstText reads the file with what the chat begins with, "" for none.
func firstText(file string) (string, error) {
	if file == "" {
		return "", nil
	}
	data, err := os.ReadFile(file) //nolint:gosec // the user names it
	if err != nil {
		return "", err
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		return "", fmt.Errorf("%s is empty", file)
	}
	return text, nil
}

// session gives the chat, with the picked model.
func (r *request) session(ctx context.Context, h *deshi.Harness) (*deshi.Session, error) {
	if r.resume == "" {
		if r.prompt == "" {
			// Browsing the screen doesn't create a chat. Its first message does.
			return nil, nil //nolint:nilnil // no chat is no error
		}
		if r.options.Model == "" {
			return nil, wrong("it needs a model: --model CONNECTION/MODEL" + known(h))
		}
		return h.Create(ctx, r.folder, r.options)
	}
	s, err := h.Open(ctx, r.resume)
	if err != nil {
		return nil, err
	}
	o := s.Options()
	if r.options.Model != "" {
		o = r.options
	} else if r.options.Effort != "" {
		o.Effort = r.options.Effort
	}
	if o != s.Options() {
		err = s.SetOptions(ctx, o)
	}
	return s, err
}

// known lists some models to pick from.
func known(h *deshi.Harness) string {
	connections, _ := h.Connections() // those that can be read will do
	if len(connections) == 0 {
		return ". There is no connection yet: add one with deshi connect add"
	}
	var models []string
	for _, c := range connections {
		list, _ := h.Models(c.Name) // the same
		for _, m := range list {
			models = append(models, "\n  "+c.Name+"/"+m.ID)
		}
	}
	if len(models) == 0 {
		return ""
	}
	return ". There are:" + strings.Join(models[:min(len(models), 20)], "") + "\n"
}

// play sends the prompt and shows the turn.
func (r *request) play(ctx context.Context, s *deshi.Session, std streams) error {
	var seen int64
	if r.resume != "" {
		for e, err := range s.History(ctx) {
			if err != nil {
				return err
			}
			seen = max(seen, e.N)
		}
	}
	id := rand.Text()
	if err := s.Send(ctx, deshi.Prompt{ID: id, Text: r.prompt, Slash: r.prompt}); err != nil {
		return chat.PromptError(err)
	}
	events := s.Events(ctx, seen+1)
	if r.resume != "" { // nobody else knows of a new one
		events = turnWith(events, id)
	}
	lines := json.NewEncoder(std.out)
	lines.SetEscapeHTML(false)
	last := ""
	for e, err := range events {
		if err != nil {
			return err
		}
		if r.json {
			if err := lines.Encode(e); err != nil {
				return err
			}
		}
		switch b := e.Body.(type) {
		case deshi.OptionsChanged:
			tellChanged(b, std)
		case deshi.Reply:
			last = b.Text
		case deshi.TurnEnded:
			if !r.json && last != "" {
				if isTerminal(std.out) { // a file or a pipe gets it as it is
					last = plain(last)
				}
				if _, err := fmt.Fprintln(std.out, strings.TrimRight(last, "\n")); err != nil {
					return err
				}
			}
			tellRunning(s, std)
			return outcome(b)
		default:
		}
	}
	return errors.New("the chat was closed")
}

// turnWith leaves out what comes before the turn that began with the message id.
// Another program may have had a turn of its own just now. Only what has changed in
// the options stays, since that holds for this turn too.
func turnWith(events iter.Seq2[deshi.Event, error], id string) iter.Seq2[deshi.Event, error] {
	return func(yield func(deshi.Event, error) bool) {
		var before []deshi.Event
		found := false
		for e, err := range events {
			if found || err != nil {
				if !yield(e, err) {
					return
				}
				continue
			}
			switch b := e.Body.(type) {
			case deshi.TurnStarted:
				before = slices.DeleteFunc(before, func(e deshi.Event) bool {
					_, stays := e.Body.(deshi.OptionsChanged)
					return !stays
				})
			case deshi.TurnEnded:
				before = nil
				continue
			case deshi.Input:
				found = b.ID == id
			default:
			}
			before = append(before, e)
			if !found {
				continue
			}
			for _, e := range before {
				if !yield(e, nil) {
					return
				}
			}
		}
	}
}

// tellChanged says what the server didn't take.
func tellChanged(o deshi.OptionsChanged, std streams) {
	if o.Moved != "" {
		say(std.err, fmt.Sprintf("The model is asked over %s now. The server refused %s", o.API, o.Moved))
	}
	if o.Refused != "" {
		line := "The model doesn't take the effort " + o.Refused + ". It goes on with the server's default."
		if o.Effort != "" {
			line = "The server rejected effort " + o.Refused + ". Using " + o.Effort + " instead."
		}
		if len(o.Named) > 0 {
			line += " The server named " + strings.Join(o.Named, ", ") + "."
		}
		say(std.err, line)
	}
}

func tellRunning(s *deshi.Session, std streams) {
	for _, c := range s.Running() {
		say(std.err, fmt.Sprintf("Stopping %s, which still runs: %s", c.Call, c.Command))
	}
}

// outcome gives the end of a turn as an error, nil if it was a good one.
func outcome(e deshi.TurnEnded) error {
	switch {
	case e.How == "done":
		return nil
	case e.Error != nil:
		return e.Error
	case e.How == "length":
		return errors.New("the reply was cut at its length limit")
	case e.How == "refused":
		return errors.New("the model refused")
	}
	return fmt.Errorf("the turn was %s", e.How)
}
