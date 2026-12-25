package main

import (
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/afrase/deshi"
)

// printModels prints what is known of each model, and who said so. It asks no
// server.
func printModels(args []string, std streams) error {
	var names []string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		names, args = args[:1], args[1:]
	}
	if err := parse(flag.NewFlagSet("deshi models", flag.ContinueOnError), args); err != nil {
		return err
	}
	harness, err := newHarness("")
	if err != nil {
		return err
	}
	if names == nil {
		all, listErr := harness.Connections()
		if err = listErr; err == nil && len(all) == 0 {
			err = errors.New("there is no connection yet: deshi connect add makes one")
		}
		for _, c := range all {
			names = append(names, c.Name)
		}
	}
	for _, name := range names {
		models, failed := harness.Models(name)
		if failed != nil {
			err = errors.Join(err, failed)
			continue
		}
		for _, m := range models {
			if _, failed := fmt.Fprintf(std.out, "%s\n  API: %s\n  efforts: %s\n  window: %s\n", plain(name+"/"+m.ID), plain(apiOf(m)), plain(effortsOf(m)), windowOf(m)); failed != nil {
				return failed
			}
		}
	}
	return err
}

func apiOf(m deshi.Model) string {
	switch m.APIFrom {
	case deshi.FromUser:
		return string(m.API) + ", as you chose"
	case deshi.FromServer:
		return string(m.API) + ", from the server's list"
	case deshi.FromCatalog:
		return string(m.API) + " is tried first, as the public list of models has it"
	case deshi.FromRefusal:
		return string(m.API) + ", since the server refused another one"
	default:
		return string(m.API) + " is tried first, nobody has named one"
	}
}

func effortsOf(m deshi.Model) string {
	levels := strings.Join(m.Efforts, ", ")
	switch {
	case m.Efforts == nil:
		return "unknown, nobody has named any; --effort takes any word"
	case len(m.Efforts) == 0 && m.EffortsFrom == deshi.FromCatalog:
		return "none, the public list of models says that it takes none"
	case len(m.Efforts) == 0:
		return "none, the model takes none"
	case m.EffortsFrom == deshi.FromUser:
		return levels + " (only you say so)"
	case m.EffortsFrom == deshi.FromRefusal:
		return levels + " (the server named them when it refused another)"
	case m.EffortsFrom == deshi.FromCatalog:
		return levels + " (from the public list of models)"
	case m.EffortsFrom == deshi.FromOthers:
		return levels + " (most models take these, nobody has confirmed them for this one)"
	default:
		return levels + " (from the server's list)"
	}
}

func windowOf(m deshi.Model) string {
	tokens := fmt.Sprintf("%d tokens", m.Limits.Window)
	switch m.LimitsFrom {
	case deshi.FromUser:
		return tokens + ", as you wrote"
	case deshi.FromServer:
		return tokens + " (from the server's list)"
	case deshi.FromCatalog:
		return tokens + " (from the public list of models)"
	default:
		return "unknown"
	}
}
