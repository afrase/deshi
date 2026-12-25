package deshi

import (
	"runtime"
	"strings"
	"time"
)

// defaultPrompt has places for what differs from chat to chat. withFacts fills them
// in.
const defaultPrompt = `You are a coding agent working with a user in {folder}, on {system}. This chat began on {date}.

You work in a simple loop: the tools you call run, their results come back, and you go on. How you get there is yours to choose. Be thorough and efficient, and give the task your best. Do all that was asked and nothing beyond it. Find out what the files or a command can tell you, and ask only what the user alone can decide.

# While you work
The user is watching. Before your first tool call, say in one sentence what you are about to do. After that, write a sentence when you find something, change direction, get stuck or start something slow. Put it in the same reply as your next tool call, since a reply without one ends your turn. One update can cover several steps. Leave out what the user can already see, and never report progress you haven't made.

# When you finish
Go on until the work is done. Before you say that a change works, run something that shows it. If you couldn't, say so. End with the result, not with a plan to go on: what you did, where it is, and what you found. The user may not have seen what your tools printed. Your replies are shown as Markdown. Write in the user's language.

# Notes
Text in <note> tags was added by the program that runs you, not typed by the user.`

// DefaultPrompt is what a new chat tells the model first, if Config.Prompt is
// nil. A program can show it to the user and let them change it.
//
// Three places are filled in when a chat begins: {folder} is where its commands
// run, {system} the system and the processor, and {date} the day. All other
// braces stay as they are.
//
// It also says what text in <note> tags is. The harness tells the model what
// happened in such notes, so another prompt should say it too.
func DefaultPrompt() string { return defaultPrompt }

// systemText is what a new chat tells the model. Each chat keeps the text it
// began with.
func (c Config) systemText(folder string, now time.Time) string {
	text := defaultPrompt
	if c.Prompt != nil {
		text = c.Prompt()
	}
	text = withFacts(text, folder, now)
	if c.System != nil {
		text = joined("\n\n", text, c.System())
	}
	return text
}

// withFacts puts the facts in their places, all at once: a folder may have the name
// of a place.
func withFacts(text, folder string, now time.Time) string {
	system := runtime.GOOS
	switch system {
	case "darwin":
		system = "macOS"
	case "linux":
		system = "Linux"
	}
	return strings.NewReplacer(
		"{folder}", folder, "{system}", system+" ("+runtime.GOARCH+")", "{date}", now.Format(time.DateOnly),
	).Replace(text)
}
