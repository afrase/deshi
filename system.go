package deshi

import (
	"fmt"
	"path/filepath"
	"runtime"
	"time"

	"github.com/afrase/deshi/internal/project"
	"github.com/afrase/deshi/prompt"
)

// defaultPrompt is rendered once, as the chat is created.
const defaultPrompt = `You are a coding agent working with a user in {{.Folder}}, on {{.System}}. This chat began on {{.Date}}.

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
// It is a Go text template over prompt.Data. See prompt.System for the
// placeholders that older prompts used.
//
// It also says what text in <note> tags is. The harness tells the model what
// happened in such notes, so another prompt should say it too.
func DefaultPrompt() string { return defaultPrompt }

// systemText is what a new chat tells the model. Each chat keeps the text it
// began with.
func (c Config) systemText(folder string, now time.Time) (string, error) {
	text := defaultPrompt
	if c.Prompt != nil {
		text = c.Prompt()
	}
	data := facts(folder, c.Program, now)
	first, err := prompt.System(text, data)
	if err != nil {
		return "", fmt.Errorf("system prompt: %w", err)
	}
	var system, instructions string
	if c.System != nil {
		system = c.System()
	}
	if c.Instructions != nil {
		instructions, err = c.Instructions(data)
		if err != nil {
			return "", fmt.Errorf("instructions: %w", err)
		}
	}
	return joined("\n\n", first, system, instructions), nil
}

func facts(folder, program string, now time.Time) prompt.Data {
	system := runtime.GOOS
	switch system {
	case "darwin":
		system = "macOS"
	case "linux":
		system = "Linux"
	}
	root, git := project.FindRepository(folder)
	return prompt.Data{
		Folder: folder, FolderName: filepath.Base(folder), ProjectRoot: root, ProjectName: filepath.Base(root), InGit: git,
		System: system + " (" + runtime.GOARCH + ")", OS: runtime.GOOS, Arch: runtime.GOARCH, Program: program,
		Date: now.Format(time.DateOnly), Time: now.Format(time.TimeOnly), Weekday: now.Weekday().String(), TimeZone: now.Format("MST"),
	}
}
