package main

import (
	"context"
	"flag"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/afrase/deshi"
)

// addConnection adds a connection, or changes the address or the key of one.
func addConnection(ctx context.Context, args []string, std streams) error {
	flags := flag.NewFlagSet("deshi connect add", flag.ContinueOnError)
	api := flags.String("api", "", "")
	address := flags.String("url", "", "")
	keyEnv := flags.String("key-env", "", "")
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		if err := parse(flags, args[1:]); err != nil {
			return err
		}
	} else if err := parse(flags, args); err != nil {
		return err
	} else {
		return wrong("the connection needs a name, right after add")
	}
	if *api == "" {
		return wrong("--api says how the server is spoken to: --api messages")
	}
	if *address == "" {
		return wrong("--url says where the server is")
	}

	harness, err := newHarness()
	if err != nil {
		return err
	}
	c := deshi.Connection{Name: args[0]}
	word := "Added "
	all, listErr := harness.Connections()
	if i := slices.IndexFunc(all, func(old deshi.Connection) bool { return old.Name == c.Name }); i >= 0 {
		c, word = all[i], "Changed " // its limits stay
	} else if listErr != nil {
		return listErr // it may be the one that can't be read
	}
	before := c
	c.API, c.BaseURL, c.KeyEnv = deshi.API(*api), *address, *keyEnv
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
		return fmt.Errorf("the connection %s is saved, but %s gave no list of models: %w", c.Name, c.Address(), err)
	}
	count := "1 model"
	if len(models) != 1 {
		count = fmt.Sprintf("%d models", len(models))
	}
	say(std.out, fmt.Sprintf("%s%s, %s: works, %s.", word, c.Name, c.Address(), count))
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
