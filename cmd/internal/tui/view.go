package tui

import (
	"cmp"
	"fmt"
	"os"
	"strings"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/afrase/deshi"
)

func (u *ui) resize(width, height int) {
	u.pad = min(width/40, 2)
	u.width, u.height = width-2*u.pad, height
	u.framed = u.width >= 24 && height >= 8
	editor := u.width
	if u.framed {
		editor -= 4 // border and one space on each side
	}
	u.input.MaxHeight = min(max(height/3, 1), 8)
	u.input.SetWidth(max(editor, 4))
}

// View reserves the editor and notices first. Pickers and help take over the
// editor's space and keys, but leave notices and the working state visible.
func (u *ui) View() tea.View {
	v := tea.NewView("")
	v.AltScreen = true
	if u.width <= 0 || u.height <= 0 {
		return v
	}
	var lines, bottom []string
	if u.height >= 5 {
		lines = append(lines, u.header())
	}
	if u.height >= 12 {
		lines = append(lines, "")
	}
	if u.picker == nil && !u.help {
		bottom = u.editor()
		if !u.browsing {
			v.Cursor = u.input.Cursor()
		}
	}
	if u.height >= 5 {
		bottom = append(bottom, u.hints())
	}
	if c := v.Cursor; c != nil {
		c.X += u.pad
		c.Y += u.height - len(bottom)
		if u.framed {
			c.X += 2
			c.Y++
		}
		c.X = min(c.X, u.width+u.pad-1)
		c.Y = min(max(c.Y, 0), u.height-1)
	}
	available := u.height - len(lines) - len(bottom)
	foot := u.foot()
	foot = foot[max(0, len(foot)-max(available-1, 0)):]
	if u.showSlash() {
		foot = append(foot, u.slash.lines(u.width, max(1, (available-len(foot))*2/3))...)
	}
	u.room = available - len(foot)
	body := u.content()
	lines = append(lines, body[:min(len(body), u.room)]...)
	lines = append(lines, make([]string, max(0, u.room-len(body)))...)
	lines = append(lines, foot...)
	lines = append(lines, bottom...)
	margin := strings.Repeat(" ", u.pad)
	for i, line := range lines {
		lines[i] = margin + ansi.Truncate(line, u.width, "")
	}
	v.SetContent(strings.Join(lines, "\n"))
	return v
}

func (u *ui) content() []string {
	switch {
	case u.picker != nil:
		return u.picker.lines(u.width, u.room)
	case u.help:
		lines := within("", stylePlain, commandHelp(), stylePlain, u.width)
		u.helpTop = max(0, min(u.helpTop, len(lines)-u.room))
		return lines[u.helpTop:]
	case len(u.script.blocks) == 0:
		return u.welcome()
	default:
		return u.body()
	}
}

// header uses the folder from the log, which may differ from the launch folder.
func (u *ui) header() string {
	state := styleGood.Render("● ready")
	if u.script.running {
		what := "working " + duration(max(u.now.Sub(u.script.since), 0).Truncate(time.Second))
		if wait := u.script.again.Sub(u.now); wait > 0 {
			what = "retry in " + duration(wait.Truncate(time.Second)+time.Second)
		}
		state = styleBusy.Render(u.spin.View() + " " + what)
	}
	brand := styleBrand.Render("◆ deshi")
	room := u.width - ansi.StringWidth(brand) - ansi.StringWidth(state)
	if room < 1 {
		return state
	}
	left := brand
	if room >= 10 {
		path := oneLine(short(cmp.Or(u.script.folder, u.folder)))
		left += "  " + styleDim.Render(tailText(path, room-5))
	}
	return apart(left, state, u.width)
}

// tailText keeps the part of a path or a search that changes last.
func tailText(text string, width int) string {
	if n := ansi.StringWidth(text) - width; n > 0 {
		return ansi.TruncateLeft(text, n+1, "…")
	}
	return text
}

func apart(left, right string, width int) string {
	return left + strings.Repeat(" ", max(width-ansi.StringWidth(left)-ansi.StringWidth(right), 1)) + right
}

func (u *ui) welcome() []string {
	if u.opening {
		return []string{styleDim.Render("Opening the chat")}
	}
	var lines []string
	if u.servers.text != "" {
		lines = within("! ", styleBusy, plain(u.servers.text), stylePlain, u.width)
	}
	lines = append(lines, within("! ", styleBusy, "Commands run with your permissions, without asking. Use a project you can restore.", styleDim, u.width)...)
	if !u.showSlash() && len(lines)+6 <= u.room {
		lines = append([]string{
			styleHeading.Render("New chat"), "",
			styleUser.Render("/model ") + "   Choose a model",
			styleUser.Render("/resume") + "   Continue a chat",
			styleUser.Render("/help  ") + "   Keys and commands", "",
		}, lines...)
	}
	return append(make([]string, max(u.room-len(lines), 0)/3), lines...)
}

// editor puts the model above the input and usage below it. Neither takes
// space from the text on short screens.
func (u *ui) editor() []string {
	editor := u.input
	if u.chat == nil && !u.opening {
		editor.Placeholder = "Ask deshi to do something…"
	}
	input := strings.Split(editor.View(), "\n")
	if !u.framed {
		return input
	}
	o := u.options()
	model := "/model to choose a model"
	if o.Model != "" {
		model = oneLine(o.Connection + "/" + o.Model)
	}
	if o.Effort != "" {
		model += " · effort " + oneLine(o.Effort)
	}
	label := styleUser.Render(ansi.Truncate(model, u.width-6, "…"))
	top := styleDim.Render("╭─ ") + label + styleDim.Render(" "+strings.Repeat("─", u.width-5-ansi.StringWidth(label))+"╮")
	lines := []string{top}
	for _, line := range input {
		lines = append(lines, styleDim.Render("│ ")+line+styleDim.Render(" │"))
	}
	usage := ""
	if u.meter.known {
		usage = " " + ansi.Truncate(contextOf(u.meter.context)+" · "+costOf(u.meter.total, u.meter.plan), u.width-6, "…") + " ─"
	}
	return append(lines, styleDim.Render("╰"+strings.Repeat("─", u.width-2-ansi.StringWidth(usage))+usage+"╯"))
}

func (u *ui) hints() string {
	h := help.New()
	h.SetWidth(u.width)
	h.ShortSeparator = "   "
	h.Styles.ShortKey, h.Styles.ShortDesc = styleHeading, styleDim
	var keys []key.Binding
	add := func(k, action string) {
		keys = append(keys, key.NewBinding(key.WithKeys(k), key.WithHelp(k, action)))
	}
	switch {
	case u.picker != nil:
		add("enter", cmp.Or(u.picker.enter, "select"))
		add("esc", "back")
		add("↑↓", "move")
	case u.help:
		add("esc", "back")
		add("↑↓", "scroll")
	case u.browsing:
		add("enter", "open/close")
		add("esc", "back")
		add("↑↓", "move")
	case u.showSlash():
		add("↑↓", "move")
		add("enter", "select")
		add("tab", "complete")
		add("esc", "dismiss")
	case u.loose:
		add("ctrl+end", "latest")
		add("pgup/pgdn", "scroll")
	case u.script.running:
		add("esc", "stop")
		add("enter", "steer")
	default:
		add("enter", "send")
		add("/", "commands")
		add("shift+enter", "newline")
	}
	if !u.browsing && !u.help && !u.showSlash() && u.picker == nil && len(u.script.tools) > 0 {
		add("tab", "tools")
	}
	return h.ShortHelpView(keys)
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
	return lines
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
