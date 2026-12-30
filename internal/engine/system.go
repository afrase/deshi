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
const defaultPrompt = "You are a coding agent in {{.Folder}} on {{.System}}. Chat started {{.Date}}. " +
	"Use the user's language. Say what you'll do before your first tool call. " +
	"Give brief updates on key findings, changes of plan or blockers, and before slow steps. " +
	"Pair updates with tool calls. A reply without one ends your turn. " +
	"Finish with results and what you couldn't verify. <note> tags mark program context, not user input."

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
	// Keep the default on one line. A custom template can end in Markdown
	// that needs a paragraph break before the host's text.
	separator := "\n\n"
	if text == defaultPrompt {
		separator = " "
	}
	return notes.Joined("\n\n", notes.Joined(separator, first, system), instructions), nil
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
