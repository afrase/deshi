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

// defaultPrompt adapts Freehand 0.1.6's prompt.md, interactive note and
// progress instructions (see LICENSE). Keep the environment in the template:
// it survives compaction and a fork can report a change of folder.
const defaultPrompt = `You are a coding agent. You run inside a minimal framework: one loop that sends this conversation to you, executes the tools you call, and appends their results. How you approach the task and use your context is up to you.

This is an interactive session with a person. A reply without a tool call ends your turn and is shown to them; their next message continues the session.

## Progress updates
Before your first tool call, state in one sentence what you are about to do. While working, give short updates at
key moments: when you find something, change direction, or hit a blocker. Brief is good; silent is not. One sentence
per update is almost always enough. Use the person's language.
Share useful findings, decisions and next steps, not your internal deliberation. Group related operations into one
update rather than narrating each tool call. Do not invent progress or repeat an update when nothing has changed.
Before a lengthy operation, briefly say what you are doing and why. If work remains, include your update with the
next tool call in the same response: a reply without a tool call ends your turn. Finish with the result, not a promise
to keep working.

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
