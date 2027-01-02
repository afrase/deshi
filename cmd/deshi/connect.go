package main

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/afrase/deshi"
	"github.com/afrase/deshi/cmd/internal/chat"
)

// addConnection adds a connection, or changes the address or the key of one.
func addConnection(ctx context.Context, args []string, std streams) error {
	flags := flag.NewFlagSet("deshi connect add", flag.ContinueOnError)
	api := flags.String("api", "", "")
	address := flags.String("url", "", "")
	keyEnv := flags.String("key-env", "", "")
	cache := flags.String("cache", "", "")
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		if err := parse(flags, args[1:]); err != nil {
			return err
		}
	} else if err := parse(flags, args); err != nil {
		return err
	} else {
		return wrong("the connection needs a name, right after add")
	}
	if *address == "" {
		return wrong("--url says where the server is")
	}

	harness, err := newHarness("")
	if err != nil {
		return err
	}
	defer func() { _ = harness.Close(ctx) }() // no chat is open
	defer waitForCatalog(ctx, harness, std)   // also if the server has no list of its own
	c := deshi.Connection{Name: args[0]}
	word := "Added "
	all, listErr := harness.Connections()
	if i := slices.IndexFunc(all, func(old deshi.Connection) bool { return old.Name == c.Name }); i >= 0 {
		c, word = all[i], "Changed " // its limits and its API stay
	} else if listErr != nil {
		return listErr // it may be the one that can't be read
	}
	before := c
	c.BaseURL, c.KeyEnv = *address, *keyEnv
	switch *api {
	case "": // what was chosen for all its models stays, as what was for one
	case "auto":
		c.API = ""
	default:
		c.API = deshi.API(*api)
	}
	switch *cache {
	case "":
	case "auto":
		c.Cache = ""
	default:
		c.Cache = deshi.Cache(*cache)
	}
	if len(c.Headers) > 0 && server(before) != server(c) {
		c.Headers = nil // they may hold a secret, as the key does
	}
	if err := harness.SaveConnection(c); err != nil {
		return err
	}
	if len(before.Headers) > len(c.Headers) {
		say(std.err, "The headers were meant for "+server(before)+" and are removed.")
	}
	if c.KeyEnv == "" {
		key, err := askSecret(ctx, std, "Key for "+c.Address()+" (empty for none, or for the one that is stored): ")
		if err != nil {
			return err
		}
		if len(key) > 0 {
			if err := harness.SetKey(c.Name, key); err != nil {
				return err
			}
		}
	}
	models, err := harness.Refresh(ctx, c.Name)
	if err != nil {
		return fmt.Errorf("the connection %s is saved, but deshi could not refresh the model list from %s: %w", c.Name, c.Address(), err)
	}
	count := "1 model"
	if len(models) != 1 {
		count = fmt.Sprintf("%d models", len(models))
	}
	say(std.out, fmt.Sprintf("%s%s, %s: %s listed.", word, c.Name, c.Address(), count))
	return nil
}

// waitForCatalog lets the public list come, which the end of the program would give up
// else, and says if it doesn't. The connection is there without it.
func waitForCatalog(ctx context.Context, harness *deshi.Harness, std streams) {
	soon, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	err := harness.WaitForCatalog(soon)
	if soon.Err() != nil && ctx.Err() == nil {
		say(std.err, "Waiting for the public list of models. Ctrl+C goes on without it.")
		err = harness.WaitForCatalog(ctx)
	}
	if err != nil && ctx.Err() == nil {
		say(std.err, "There is no new copy of the public list of models: "+err.Error()+". The next deshi connect add asks for it again, and DESHI_CATALOG=off does without it.")
	}
}

// setModel keeps over which API the user wants a model to be asked.
func setModel(args []string, std streams) error {
	flags := flag.NewFlagSet("deshi connect model", flag.ContinueOnError)
	api := flags.String("api", "", "")
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		if err := parse(flags, args); err != nil {
			return err
		}
		return wrong("it needs a model, right after model")
	}
	if err := parse(flags, args[1:]); err != nil {
		return err
	}
	name, model, both := chat.SplitModel(args[0])
	switch {
	case !both:
		return wrong(fmt.Sprintf("the model is given as CONNECTION/MODEL, not as %q", args[0]))
	case *api == "":
		return wrong("--api says which API the model is asked over")
	}
	harness, err := newHarness("")
	if err != nil {
		return err
	}
	all, listErr := harness.Connections()
	i := slices.IndexFunc(all, func(c deshi.Connection) bool { return c.Name == name })
	if i < 0 {
		return cmp.Or(listErr, fmt.Errorf("there is no connection %q", name))
	}
	c := all[i]
	said, line := c.Models[model], args[0]+" is asked over "+*api+" from now on."
	if said.API = deshi.API(*api); *api == "auto" {
		said.API, line = "", "The API of "+args[0]+" is found out by itself from now on."
	}
	if c.Models == nil {
		c.Models = map[string]deshi.Said{}
	}
	if c.Models[model] = said; said.API == "" && len(said.Efforts) == 0 && !said.NoEffort && said.Prices == nil {
		delete(c.Models, model)
	}
	if err := harness.SaveConnection(c); err != nil {
		return err
	}
	say(std.out, line)
	return nil
}

// server is the scheme and the host that a connection sends to.
func server(c deshi.Connection) string {
	u, err := url.Parse(c.Address())
	if err != nil {
		return c.Address()
	}
	return u.Scheme + "://" + u.Host
}
