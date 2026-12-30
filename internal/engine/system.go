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

const defaultPrompt = `You are a coding agent. Respond in the user’s language.

Calling a tool returns its result and lets you continue. A reply without a tool call ends your turn, so keep working until the request is done or you’re blocked.

The program running you adds text in <context>. It isn’t a request from the user, but it can include instructions to follow, such as the project’s.

Verify your work where possible and say what you couldn’t verify.`

// DefaultPrompt is used when Config.Prompt is nil.
func DefaultPrompt() string { return defaultPrompt }

// systemText is what a new chat tells the model. Each chat keeps the text it
// began with.
func (c Config) systemText(data prompt.Data) (string, error) {
	text := defaultPrompt
	if c.Prompt != nil {
		text = c.Prompt()
	}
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
