package main

import (
	"fmt"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/afrase/deshi"
)

// View draws the screen: the chat, or what is over it, then what waits, the input
// and a line with the state.
func (u *ui) View() tea.View {
	v := tea.NewView("")
	v.AltScreen = true
	if u.width == 0 || u.height == 0 {
		return v
	}
	input := strings.Split(u.input.View(), "\n")
	foot := u.foot()
	foot = foot[max(0, len(foot)+len(input)+2-u.height):] // the chat keeps a line
	u.room = max(u.height-len(foot)-len(input)-1, 1)

	var lines []string
	switch {
	case u.picker != nil:
		lines = u.picker.lines(u.width, u.room)
	case u.help:
		lines = within("", stylePlain, helpText, stylePlain, u.width)
	case len(u.script.blocks) == 0:
		lines = u.welcome()
	default:
		lines = u.body()
	}
	lines = append(lines[:min(len(lines), u.room)], make([]string, max(u.room-len(lines), 0))...)
	lines = append(lines, foot...)
	above := len(lines)
	lines = append(append(lines, input...), u.status())
	v.SetContent(strings.Join(lines, "\n"))
	if u.picker == nil && !u.browsing {
		if v.Cursor = u.input.Cursor(); v.Cursor != nil {
			v.Cursor.Y += above
		}
	}
	return v
}

// body gives the part of the chat that is shown.
func (u *ui) body() []string {
	last := max(u.length()-u.room, 0)
	if u.top = min(u.top, last); !u.loose {
		u.top = last
	}
	var lines []string
	skip := u.top
	for _, b := range u.script.blocks {
		more := b.lines(u.width, b == u.shownCursor())
		if skip >= len(more) {
			skip -= len(more)
			continue
		}
		lines = append(lines, more[skip:]...)
		if skip = 0; len(lines) >= u.room {
			break
		}
	}
	return lines
}

func (u *ui) welcome() []string {
	if u.opening {
		return []string{styleDim.Render("Opening the chat")}
	}
	text := "A new chat in " + short(u.folder)
	if u.servers.text != "" { // first, for a small window
		text += "\n\n" + u.servers.text
	}
	text += "\n\ndeshi runs commands with your permissions, without asking. Use it in a folder that you can restore."
	return within("", stylePlain, plain(text), styleDim, u.width)
}

// foot is what stands between the chat and the input.
func (u *ui) foot() []string {
	var lines []string
	put := func(text string) { lines = append(lines, ansi.Truncate(text, u.width, "...")) }
	for _, p := range u.sending {
		put(styleBusy.Render("> "+oneLine(p.Text)) + styleDim.Render(" (waits for the next step)"))
	}
	if jobs := u.script.jobs(); len(jobs) > 0 {
		names := make([]string, 0, len(jobs))
		for _, t := range jobs {
			names = append(names, t.call+" "+ansi.Truncate(t.title(), 30, "..."))
		}
		put(styleBusy.Render(fmt.Sprintf("In the background (%d): ", len(jobs))) + strings.Join(names, ", ") + styleDim.Render("  /jobs"))
	}
	if u.browsing {
		put(styleDim.Render("up and down move, enter opens and closes, esc goes back"))
	}
	if u.notice != "" {
		style := styleDim
		if u.bad {
			style = styleBad
		}
		const most = 4 // an error of a server can be long
		notice := within("", stylePlain, plain(u.notice), style, u.width)
		if len(notice) > most {
			notice = append(notice[:most-1], style.Render("... (more than fits here)"))
		}
		lines = append(lines, notice...)
	}
	return append(lines, styleDim.Render(strings.Repeat("─", u.width)))
}

// status is the last line: what goes on, the model, the context and the cost.
func (u *ui) status() string {
	state, style := "ready", styleGood
	if u.script.running {
		state, style = "working "+duration(max(u.now.Sub(u.script.since), 0).Truncate(1e9)), styleBusy
		if wait := u.script.again.Sub(u.now); wait > 0 {
			state = "trying again in " + duration(wait.Truncate(1e9)+1e9)
		}
		state += ", esc stops"
	}
	parts := []string{}
	o := u.options()
	if o.Model == "" {
		parts = append(parts, "no model, /model picks one")
	} else {
		parts = append(parts, oneLine(o.Connection+"/"+o.Model))
	}
	if o.Effort != "" {
		parts = append(parts, "effort "+oneLine(o.Effort))
	}
	if u.meter.known {
		parts = append(parts, contextOf(u.meter.context), costOf(u.meter.total, u.meter.plan))
	}
	text := style.Render(state) + styleDim.Render(" | "+strings.Join(parts, " | "))
	return ansi.Truncate(text, u.width, "...")
}

// contextOf says how full the model's window is. The count is an estimate.
func contextOf(c deshi.ContextReport) string {
	if c.Window == 0 {
		return "context " + count(c.Tokens)
	}
	return fmt.Sprintf("context %s of %s (%d%%)", count(c.Tokens), count(c.Window), c.Tokens*100/c.Window)
}

// costOf keeps what the server reported apart from what is only an estimate, and
// says if there is more that nobody has priced.
func costOf(t deshi.Totals, plan bool) string {
	var parts []string
	if t.Cost > 0 {
		parts = append(parts, dollars(t.Cost))
	}
	if t.Estimate > 0 {
		parts = append(parts, "about "+dollars(t.Estimate))
	}
	switch {
	case plan && len(parts) > 0:
		return "your plan, at API prices " + strings.Join(parts, " + ")
	case plan:
		return "your plan"
	case t.Requests > 0 && t.Unpriced == t.Requests:
		return "cost unknown"
	case len(parts) == 0:
		parts = []string{"$0"}
	}
	if t.Unpriced > 0 {
		parts = append(parts, fmt.Sprintf("%d requests without a price", t.Unpriced))
	}
	return strings.Join(parts, " + ")
}

func dollars(usd float64) string {
	if usd < 0.01 {
		return fmt.Sprintf("$%.4f", usd)
	}
	return fmt.Sprintf("$%.2f", usd)
}

// short writes a path in the home folder with a ~.
func short(path string) string {
	home, err := os.UserHomeDir()
	if below, ok := strings.CutPrefix(path, home+"/"); err == nil && ok {
		return "~/" + below
	}
	return path
}
