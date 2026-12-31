// Package tui runs the interactive mode of deshi.
package tui

import (
	"context"
	"io"
	"os"

	tea "charm.land/bubbletea/v2"

	"github.com/afrase/deshi"
)

// Run returns the ID to resume on exit. A new chat has no ID until the first send.
func Run(ctx context.Context, in *os.File, out io.Writer, h *deshi.Harness, folder string, picked deshi.Options, chat *deshi.Session) (string, error) {
	screen := newUI(ctx, h, folder, picked, chat)
	_, err := tea.NewProgram(screen, tea.WithContext(ctx), tea.WithInput(in), tea.WithOutput(out), tea.WithoutSignalHandler()).Run()
	if screen.chat == nil {
		return "", err
	}
	return screen.chat.Info().ID, err
}
