package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math"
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
	var warn float64
	if mode == "context" {
		flags.BoolVar(&text, "text", false, "include private text")
		flags.Int64Var(&at, "at", 0, "last record")
	} else {
		flags.Float64Var(&warn, "warn-usd", 0, "warn above this amount")
	}
	if err := parse(flags, args); err != nil {
		return err
	}
	if mode == "context" && id == "" {
		return wrong("context needs a chat ID")
	}
	if warn < 0 || math.IsNaN(warn) || math.IsInf(warn, 0) {
		return wrong("give a nonnegative amount")
	}
	h, err := newHarness("")
	if err != nil {
		return err
	}
	enc := json.NewEncoder(std.out)
	if mode == "context" {
		c, err := h.Inspect(ctx, id, at)
		if err != nil {
			return err
		}
		if !text {
			for i := range c.Sections {
				c.Sections[i].Text = ""
			}
		}
		return enc.Encode(c)
	}
	if id == "" {
		all, err := h.Spending(ctx)
		if err != nil {
			return err
		}
		warnAbove(std, warn, all.Total.Cost+all.Total.Estimate)
		return enc.Encode(all)
	}
	a, err := h.Accounting(ctx, id)
	if err != nil {
		return err
	}
	warnAbove(std, warn, a.Total.Cost+a.Total.Estimate)
	return enc.Encode(a)
}

func warnAbove(std streams, limit, total float64) {
	if limit > 0 && total > limit {
		say(std.err, fmt.Sprintf("Spending including estimates ($%.4f) exceeds $%.4f.", total, limit))
	}
}
