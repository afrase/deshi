package main

import (
	"context"
	"encoding/json"
	"flag"
	"strings"
)

func inspect(ctx context.Context, args []string, std streams) error {
	mode, args := args[0], args[1:]
	var id string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		id, args = args[0], args[1:]
	}
	flags := flag.NewFlagSet("deshi "+mode, flag.ContinueOnError)
	var text bool
	var at int64
	if mode == "context" {
		flags.BoolVar(&text, "text", false, "include private text")
		flags.Int64Var(&at, "at", 0, "last record")
	}
	if err := parse(flags, args); err != nil {
		return err
	}
	if mode != "usage" && id == "" {
		return wrong(mode + " needs a chat ID")
	}
	h, err := newHarness("")
	if err != nil {
		return err
	}
	enc := json.NewEncoder(std.out)
	if mode == "capabilities" {
		c, err := h.Capabilities(ctx, id)
		if err != nil {
			return err
		}
		return enc.Encode(c)
	}
	if mode == "context" {
		c, err := h.Inspect(ctx, id, at)
		if err != nil {
			return err
		}
		if !text {
			for i := range c.Sections {
				c.Sections[i].Text, c.Sections[i].Title = "", ""
			}
		}
		return enc.Encode(c)
	}
	if id == "" {
		all, err := h.Spending(ctx)
		if err != nil {
			return err
		}
		return enc.Encode(all)
	}
	a, err := h.Accounting(ctx, id)
	if err != nil {
		return err
	}
	for i := range a.Turns {
		a.Turns[i].Title = "" // private text, which only context --text prints
	}
	return enc.Encode(a)
}
