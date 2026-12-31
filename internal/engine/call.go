package engine

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/notes"
	"github.com/afrase/deshi/internal/orderedjson"
	"github.com/afrase/deshi/internal/shell"
)

// meant extracts the command, wait and optional description from a shell call.
// Other tools keep their arguments as they came, if they are a JSON object.
//
// A server that gives no name can only mean the shell, or the arguments say
// that it doesn't.
func meant(c log.Call) log.Call {
	received := string(c.Input)
	if c.Tool != "" && c.Tool != log.Bash {
		if _, err := orderedjson.ParseObject(c.Input); err != nil {
			c.Input, c.Bad = nil, received
		}
		return c
	}
	c.Tool, c.Input = "", nil
	var args struct {
		Command     string
		Wait        json.RawMessage
		Description json.RawMessage
	}
	if err := json.Unmarshal([]byte(received), &args); err != nil || strings.TrimSpace(args.Command) == "" {
		c.Bad = received
		return c
	}
	c.Command, c.Wait = args.Command, seconds(string(args.Wait))
	// A malformed display hint must not prevent an otherwise valid command.
	if len(args.Description) != 0 {
		_ = json.Unmarshal(args.Description, &c.Description)
	}
	return c
}

// seconds reads a wait that the model asked for, also one written as a
// text or with a fraction. In the log 0 means that it didn't, so the
// shortest is 1.
func seconds(wait string) int {
	f, err := strconv.ParseFloat(strings.Trim(wait, `"`), 64)
	if err != nil || math.IsNaN(f) {
		return 0
	}
	return int(math.Ceil(min(max(f, 1), math.MaxInt32)))
}

// useless is what a call gets that can't run, in a chat with these tools, or ""
// for one that can. After a crash it has to be the same.
func useless(c log.Call, tools []log.Tool) string {
	switch {
	case c.Tool != "" && !has(tools, c.Tool):
		hint := ""
		if has(tools, mcp) {
			hint = ". For a server's tool call mcp"
		}
		return fmt.Sprintf("[not run: there is no tool %q%s]", notes.Brief(c.Tool), hint)
	case c.Bad == "":
		return ""
	case c.Tool == "":
		return shell.NotRunArguments(c.Bad, "have no command")
	default:
		return shell.NotRunArguments(c.Bad, "are not a JSON object")
	}
}

func has(tools []log.Tool, name string) bool {
	return slices.ContainsFunc(tools, func(t log.Tool) bool { return t.Name == name })
}
