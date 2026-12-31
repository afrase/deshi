package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
)

type slashCommand struct{ name, args, about string }

// Keep /help and the popover in the same order, with the same descriptions.
var commands = []slashCommand{
	{"/model", " [CONNECTION/MODEL]", "Choose a model"},
	{"/effort", " [LEVEL]", "Set reasoning effort"},
	{"/resume", "", "Continue a saved chat"},
	{"/new", "", "Start a new chat in the launch folder"},
	{"/jobs", "", "Show or stop background commands"},
	{"/compact", " [HINT]", "Shorten the chat; HINT says what to keep"},
	{"/continue", "", "Continue after a failure or a stop"},
	{"/help", "", "Show keys and commands"},
	{"/quit", "", "Quit deshi"},
}

func commandHelp() string {
	var b strings.Builder
	b.WriteString(helpText + "\n\nCommands\n")
	for _, c := range commands {
		fmt.Fprintf(&b, "  %-28s%s\n", c.name+c.args, c.about)
	}
	return b.String() + "\n" + helpEnd
}

// The editor still owns the text. Only a single slash word at the start
// of a message offers completions, never arguments or paths within a prompt.
func (u *ui) slashPrefix() string {
	if u.input.LineCount() != 1 || u.input.Column() != u.input.Length() {
		return ""
	}
	text := u.input.Value()
	if !strings.HasPrefix(text, "/") || strings.Contains(text[1:], "/") || strings.IndexFunc(text, unicode.IsSpace) >= 0 {
		return ""
	}
	return text
}

type slashMenu struct {
	folder  string
	skills  []choice
	matches []choice
	at      int
}

type slashSkills struct {
	menu   *slashMenu
	skills []choice
}

func (u *ui) showSlash() bool {
	return u.slash != nil && len(u.slash.matches) > 0 && !u.browsing && !u.help && u.picker == nil && u.height >= 2
}

// Show built-ins immediately. Read skills once per menu, off the UI thread.
func (u *ui) suggest(prefix string) tea.Cmd {
	if prefix == "" {
		u.slash = nil
		return nil
	}
	folder := cmp.Or(u.script.folder, u.folder)
	if u.slash != nil && u.slash.folder == folder {
		u.slash.at = 0
		u.slash.filter(prefix)
		return nil
	}
	m := &slashMenu{folder: folder}
	u.slash = m
	m.filter(prefix)
	h := u.harness
	return func() tea.Msg {
		result := slashSkills{menu: m}
		skills, _ := h.Skills(folder) // suggestions only; Send reports skill errors
		for _, s := range skills {
			name := "/" + s.Name
			if s.ForUser() && !builtin(name) {
				result.skills = append(result.skills, choice{name: name, about: "Skill · " + oneLine(s.Description)})
			}
		}
		return result
	}
}

func builtin(name string) bool {
	return slices.ContainsFunc(commands, func(c slashCommand) bool { return c.name == name })
}

func (m *slashMenu) filter(prefix string) {
	m.matches = m.matches[:0]
	for _, c := range commands {
		if strings.HasPrefix(c.name, prefix) {
			m.matches = append(m.matches, choice{name: c.name, about: c.about})
		}
	}
	for _, c := range m.skills {
		if strings.HasPrefix(c.name, prefix) {
			if c.name == prefix {
				// An exact skill name takes precedence over a partial command.
				m.at = len(m.matches)
			}
			m.matches = append(m.matches, c)
		}
	}
}

func (u *ui) slashKey(key string) (tea.Cmd, bool) {
	m := u.slash
	switch key {
	case "up", "ctrl+p":
		m.at = (m.at + len(m.matches) - 1) % len(m.matches)
	case "down", "ctrl+n":
		m.at = (m.at + 1) % len(m.matches)
	case "esc":
		u.slash = nil
	case "enter", "tab":
		name := m.matches[m.at].name
		u.slash = nil
		// Leave room for arguments. Selecting a skill shouldn't send a
		// message until the user has finished writing it.
		if key == "tab" || !builtin(name) && u.input.Value() != name {
			u.input.SetValue(name + " ")
			return nil, true
		}
		u.input.SetValue(name)
		return u.enter(), true
	default:
		return nil, false
	}
	return nil, true
}

func (m *slashMenu) lines(width, height int) []string {
	var lines []string
	if height >= 3 && width >= 22 {
		position := fmt.Sprintf("%d / %d", m.at+1, len(m.matches))
		line := strings.Repeat("─", max(width-len("Commands  ")-len(position), 0))
		lines = append(lines, styleBrand.Render("Commands")+styleDim.Render(" "+line+" "+position))
	}
	room := min(12, height-len(lines))
	return append(lines, choiceRows(m.matches, m.at, width, room)...)
}
