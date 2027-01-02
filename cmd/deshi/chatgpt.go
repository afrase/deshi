package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/afrase/deshi"
)

// web makes the requests of the command. nil is the library's own. Changed by tests only.
var web *http.Client

// chatGPT signs the user in to ChatGPT or out, or says who is signed in.
func chatGPT(ctx context.Context, args []string, std streams) (err error) {
	what := ""
	if len(args) > 0 {
		what, args = args[0], args[1:]
	}
	switch what {
	case "login", "logout", "status":
	case "-h", "-help", "--help":
		return flag.ErrHelp
	default:
		return wrong("after chatgpt comes login, logout or status")
	}
	name := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		name, args = args[0], args[1:]
	}
	if err := parse(flag.NewFlagSet("deshi chatgpt "+what, flag.ContinueOnError), args); err != nil {
		return err
	}
	harness, err := newHarness("")
	if err != nil {
		return err
	}
	defer func() {
		within, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		err = errors.Join(err, harness.Close(within))
	}()
	if what == "status" {
		return chatGPTStatus(harness, name, std)
	}
	if name == "" {
		name = "chatgpt"
	}
	if what == "login" {
		return chatGPTLogin(ctx, harness, name, std)
	}
	err = harness.SignOutChatGPT(ctx, name)
	if err == nil {
		said := "You are signed out of ChatGPT."
		if name != "chatgpt" { // else it only says the same twice
			said = fmt.Sprintf("You are signed out of ChatGPT in the connection %q.", name)
		}
		say(std.err, said)
	}
	return err
}

func chatGPTLogin(ctx context.Context, harness *deshi.Harness, name string, std streams) error {
	err := harness.SignInChatGPT(ctx, name, func(address string) error {
		say(std.err, "Continue with ChatGPT in the browser. If it does not open, go to this address on this machine:\n\n"+address+"\n")
		if err := browse(address); err != nil {
			say(std.err, "The browser did not open: "+err.Error())
		}
		return nil // the user can still go there
	})
	if errors.Is(err, deshi.ErrNotKept) { // which would be of no use, as this program ends now
		err = fmt.Errorf("the sign-in worked, but this machine has no key store that could keep it: %w", err)
		if failed := harness.SignOutChatGPT(ctx, name); errors.Is(failed, deshi.ErrChatGPTNotRevoked) {
			err = errors.Join(err, failed)
		}
		return err
	}
	if err != nil {
		return err
	}
	defer waitForCatalog(ctx, harness, std)
	say(std.out, "You are using your ChatGPT plan. See and limit its use at "+deshi.ChatGPTUsage)
	models, err := harness.Refresh(ctx, name)
	if err != nil {
		return fmt.Errorf("you are signed in, but deshi could not refresh the model list from ChatGPT: %w", err)
	}
	say(std.out, fmt.Sprintf("It has %d models. To see them: deshi models %s", len(models), name))
	return nil
}

// chatGPTStatus prints a line for each connection that uses a plan, or for that one.
func chatGPTStatus(harness *deshi.Harness, name string, std streams) error {
	all, err := harness.Connections()
	found := false
	for _, c := range all {
		if c.Account != deshi.AccountChatGPT || name != "" && c.Name != name {
			continue
		}
		found = true
		s, failed := harness.ChatGPT(c.Name)
		if failed != nil {
			return failed
		}
		state := "signed out"
		switch {
		case s.SignedIn:
			state = "signed in"
		case s.NoPlan:
			state = "signed out, since the use of the plan was not allowed"
		}
		if s.Email != "" {
			state += ", " + s.Email
		}
		say(std.out, c.Name+": "+state)
	}
	if !found && err == nil {
		say(std.err, "You have not signed in to ChatGPT yet. To do so: deshi chatgpt login")
	}
	return err
}
