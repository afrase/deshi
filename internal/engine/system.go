package engine

import (
	"fmt"
	"path/filepath"
	"runtime"
	"time"

	"github.com/afrase/deshi/internal/notes"
	"github.com/afrase/deshi/internal/project"
	"github.com/afrase/deshi/prompt"
)

// Keep the environment in the template so it survives compaction. A fork
// can report a change of folder without changing the original prompt.
const defaultPrompt = `You are a coding agent. Choose how to carry out the user's request and manage your context.
Each tool result lets you continue working. A reply with no tool calls ends the turn. The user's next message resumes the chat.

## Progress updates
Tell the user your first step in one sentence before calling a tool. Give a brief update when you learn something important, change course or get stuck. Explain a slow step before you start it.
Use the user's language. Cover related actions together. Skip routine details, private reasoning and repeated updates.
Send each update alongside your next tool call. When you're done, report the result, where to find it and what you couldn't verify.

## Context
Commands run in {{.Folder}} on {{.System}}. This chat began on {{.Date}}.
Text in <note> tags was added by the program that runs you, not typed by the user.`

// DefaultPrompt is used when Config.Prompt is nil.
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
	return notes.Joined("\n\n", first, system, instructions), nil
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
