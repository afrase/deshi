package main

import (
	"cmp"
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

// lines gives the picker in that much room.
func (p *picker) lines(width, height int) []string {
	keys := "enter " + cmp.Or(p.enter, "picks") + ", esc goes back"
	if p.keys != "" {
		keys += ", " + p.keys
	}
	lines := []string{
		styleHeading.Render(ansi.Truncate(plain(p.title), width, "...")),
		styleDim.Render(ansi.Truncate(keys, width, "...")),
		ansi.Truncate(styleUser.Render("/ ")+plain(p.typed), width, "..."),
	}
	shown := p.shown()
	if len(shown) == 0 {
		text := "Nothing has these words"
		if len(p.all) == 0 {
			text = p.empty
		}
		return append(lines, within("  ", stylePlain, plain(text), styleDim, width)...)
	}
	at := min(p.at, len(shown)-1)
	room := max(height-len(lines), 1)
	from := max(0, min(at-room/2, len(shown)-room))
	column := 0
	for _, c := range shown {
		column = max(column, min(ansi.StringWidth(oneLine(c.name)), width/2))
	}
	for i, c := range shown[from:min(from+room, len(shown))] {
		name := ansi.Truncate(oneLine(c.name), max(column, 1), "...")
		name += strings.Repeat(" ", max(column-ansi.StringWidth(name), 0))
		style := stylePlain
		if from+i == at {
			style = stylePicked
		}
		row := "  " + style.Render(name) + "  " + styleDim.Render(oneLine(c.about))
		lines = append(lines, ansi.Truncate(row, width, "..."))
	}
	return lines
}
