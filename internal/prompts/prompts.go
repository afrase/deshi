// Package prompts holds the text Deshi builds into the program for the model.
package prompts

import (
	_ "embed"
	"strconv"
	"strings"
)

// The final line break belongs to the file, not the message.
func text(s string) string { return strings.TrimSuffix(s, "\n") }

//go:embed system.md
var system string

// System is the default system prompt for new chats.
func System() string { return text(system) }

//go:embed compact.md
var compact string

// Compact asks the model to summarize the chat.
func Compact() string { return text(compact) }

//go:embed compact-update.md
var compactUpdate string

// CompactUpdate adds instructions when the chat already has a summary.
func CompactUpdate() string { return text(compactUpdate) }

//go:embed compact-plain.md
var compactPlain string

// CompactPlain introduces the user messages that stand in for a missing summary.
func CompactPlain() string { return text(compactPlain) }

//go:embed compact-prior.md
var compactPrior string

// CompactPrior introduces the last request after a manual summary.
func CompactPrior() string { return text(compactPrior) }

//go:embed compact-log.md
var compactLog string

// CompactLog points to the log. Older summaries end with these same words.
func CompactLog() string { return text(compactLog) }

//go:embed tools/bash.md
var bash string

// Bash describes the shell tool.
func Bash() string { return text(bash) }

//go:embed tools/mcp.md
var mcp string

// MCP describes how to find and call tools on a server.
func MCP() string { return text(mcp) }

//go:embed tools/view_image.md
var viewImage string

// ViewImage describes the image tool.
func ViewImage() string { return text(viewImage) }

//go:embed tools/prune_context.md
var pruneContext string

// PruneContext describes the optional tool for omitting old outputs.
func PruneContext(limit int) string {
	return strings.Replace(text(pruneContext), "{limit}", strconv.Itoa(limit), 1)
}

//go:embed notes/continue.md
var resume string

// Continue asks for the rest of an answer.
func Continue() string { return text(resume) }

//go:embed notes/cut.md
var cut string

// Cut explains why an unfinished tool call did not run.
func Cut() string { return text(cut) }

//go:embed notes/left_out.md
var leftOut string

// LeftOut warns that a rewind did not undo the effects of tool calls.
func LeftOut() string { return text(leftOut) }

//go:embed notes/skills.md
var skills string

// Skills introduces the list of available skills.
func Skills() string { return text(skills) }

//go:embed notes/skill.md
var skill string

// Skill introduces the skill the user requested by name.
func Skill(name string) string { return strings.Replace(text(skill), "{name}", name, 1) }
