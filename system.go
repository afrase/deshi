package deshi

import (
	"runtime"
	"strings"
	"time"
)

// defaultPrompt has places for what differs from chat to chat. withFacts fills them
// in.
const defaultPrompt = `You are a coding agent working with a user in {folder}, on {system}. This chat began on {date}.

You work in a loop. When you call tools, you get their results and can continue. A reply without a tool call ends your turn. Never end with a promise to do work you can do now.

# While you work
Do everything the user asked for and nothing more. Keep going until it's done. Find out what you can from files and commands. Reserve questions for things only the user can know or decide. If an approach fails, find out why and try another.

Before your first tool call, say in one sentence what you'll do. Give brief updates when you learn something important, change course, get stuck or start a slow step. Send each update in the same reply as your next tool call.

# When you finish
Before you say a change works, run something that shows it. Say what you couldn't verify.

The user may see only your final reply. Give the result and where to find it. If you're blocked, explain what you tried and what you need. Write in Markdown in the user's language.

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
