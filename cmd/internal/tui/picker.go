package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// choice is a line of a picker.
type choice struct {
	name, about string

	pick func() tea.Cmd
	stop func() tea.Cmd // for ctrl+x, nil for none
}

// picker is a list to choose from. What is typed narrows it.
type picker struct {
	title string
	enter string // what enter does; "" for picks
	keys  string // what else there is to press
	empty string // what to say if there is nothing to choose
	all   []choice
	typed string
	at    int // the line that is picked, of those that are shown

	other   func(typed string) tea.Cmd // takes what no line has, nil if that can't be
	cancel  func() tea.Cmd             // nil for nothing
	refresh func() tea.Cmd             // for ctrl+r, nil for none
}

// shown gives the lines that have all the words that were typed.
func (p *picker) shown() []choice {
	words := strings.Fields(strings.ToLower(p.typed))
	var shown []choice
	exact := false
	for _, c := range p.all {
		text := strings.ToLower(c.name + " " + c.about)
		if !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(text, w) }) {
			shown = append(shown, c)
		}
		exact = exact || c.name == strings.TrimSpace(p.typed)
	}
	if typed := strings.TrimSpace(p.typed); p.other != nil && typed != "" && !exact {
		shown = append(shown, choice{name: typed, about: "as you typed it", pick: func() tea.Cmd { return p.other(typed) }})
	}
	return shown
}

func (p *picker) write(text string) {
	// Not oneLine: a space at the end stands, since more may be typed.
	p.typed, p.at = p.typed+strings.ReplaceAll(plain(text), "\n", " "), 0
}

// press takes a key. With done the picker goes away.
func (p *picker) press(k tea.KeyPressMsg) (cmd tea.Cmd, done bool) {
	shown := p.shown()
	p.at = min(p.at, max(len(shown)-1, 0))
	switch k.String() {
	case "esc":
		if p.cancel != nil {
			return p.cancel(), true
		}
		return nil, true
	case "enter":
		if len(shown) > 0 {
			return shown[p.at].pick(), true
		}
	case "ctrl+x":
		if len(shown) > 0 && shown[p.at].stop != nil {
			return shown[p.at].stop(), true
		}
	case "ctrl+r":
		if p.refresh != nil {
			return p.refresh(), false
		}
	case "up", "ctrl+p":
		p.at = max(p.at-1, 0)
	case "down", "ctrl+n":
		p.at = min(p.at+1, max(len(shown)-1, 0))
	case "pgup":
		p.at = max(p.at-10, 0)
	case "pgdown":
		p.at = min(p.at+10, max(len(shown)-1, 0))
	case "backspace":
		if runes := []rune(p.typed); len(runes) > 0 {
			p.typed, p.at = string(runes[:len(runes)-1]), 0
		}
	case "ctrl+u":
		p.typed, p.at = "", 0
	default:
		if k.Text != "" {
			p.write(k.Text)
		}
	}
	return nil, false
}

// lines keeps the selected row in view, even when only one row fits.
func (p *picker) lines(width, height int) []string {
	shown := p.shown()
	at := min(p.at, max(len(shown)-1, 0))
	var lines []string
	if height >= 3 {
		title := styleHeading.Render(oneLine(p.title))
		if len(shown) > 0 {
			title = apart(title, styleDim.Render(fmt.Sprintf("%d / %d", at+1, len(shown))), width)
		}
		lines = append(lines, title)
	}
	if height >= 2 {
		search := styleUser.Render("/ ") + tailText(p.typed, width-3) + styleUser.Render("▏")
		if p.typed == "" {
			search += styleDim.Render("Type to filter")
		}
		if ansi.StringWidth(search)+len(p.keys)+2 <= width {
			search = apart(search, styleDim.Render(p.keys), width)
		}
		lines = append(lines, search)
	}
	if height >= 6 {
		lines = append(lines, styleDim.Render(strings.Repeat("─", width)))
	}
	if len(shown) == 0 {
		text := "No matches"
		if len(p.all) == 0 {
			text = p.empty
		}
		return append(lines, within("  ", stylePlain, plain(text), stylePlain, width)...)
	}
	return append(lines, choiceRows(shown, at, width, max(height-len(lines), 1))...)
}

// choiceRows keeps the selection near the middle when the list has to scroll.
func choiceRows(shown []choice, at, width, room int) []string {
	var lines []string
	from := max(0, min(at-room/2, len(shown)-room))
	column := 0
	for _, c := range shown {
		column = max(column, min(ansi.StringWidth(oneLine(c.name)), width/2))
	}
	for i, c := range shown[from:min(from+room, len(shown))] {
		mark, style := "  ", stylePlain
		if from+i == at {
			mark, style = "› ", styleUser
		}
		name := oneLine(c.name)
		if width < 40 || c.about == "" {
			lines = append(lines, style.Render(ansi.Truncate(mark+name, width, "…")))
			continue
		}
		name = ansi.Truncate(name, column, "…")
		space := strings.Repeat(" ", column-ansi.StringWidth(name)+3)
		row := style.Render(mark+name) + space + styleDim.Render(oneLine(c.about))
		lines = append(lines, ansi.Truncate(row, width, "…"))
	}
	return lines
}
