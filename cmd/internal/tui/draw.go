package tui

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// The terminal's own colors, so that its theme decides how they look.
var (
	styleBrand   = lipgloss.NewStyle().Foreground(lipgloss.Magenta).Bold(true)
	styleUser    = lipgloss.NewStyle().Foreground(lipgloss.Cyan).Bold(true)
	styleTool    = lipgloss.NewStyle().Foreground(lipgloss.Blue)
	styleGood    = lipgloss.NewStyle().Foreground(lipgloss.Green)
	styleBusy    = lipgloss.NewStyle().Foreground(lipgloss.Yellow)
	styleBad     = lipgloss.NewStyle().Foreground(lipgloss.Red)
	styleDim     = lipgloss.NewStyle().Faint(true)
	stylePlain   = lipgloss.NewStyle()
	stylePicked  = lipgloss.NewStyle().Reverse(true)
	styleHeading = lipgloss.NewStyle().Bold(true)
)

// drawing is a block as lines, kept until the block or the width changes.
type drawing struct {
	width  int
	picked bool
	lines  []string
}

// lines gives a block for the screen, with an empty line at its end.
func (b *block) lines(width int, picked bool) []string {
	if b.drawn.lines != nil && b.drawn.width == width && b.drawn.picked == picked {
		return b.drawn.lines
	}
	b.drawn = drawing{width: width, picked: picked, lines: append(b.draw(width, picked), "")}
	return b.drawn.lines
}

func (b *block) draw(width int, picked bool) []string {
	switch b.kind {
	case kindUser:
		return within("> ", styleUser, plain(b.text), stylePlain.Bold(true), width)
	case kindReply:
		return within("◆ ", styleBrand, plain(b.text), stylePlain, width)
	case kindFailure:
		return within("! ", styleBad, plain(b.text), styleBad, width)
	case kindTool:
		return b.tool.draw(width, b.open, picked)
	default:
	}
	if b.detail == "" {
		return within("- ", styleDim, plain(b.text), styleDim, width)
	}
	lines := []string{head(b.open, picked, plain(b.text), styleDim, width)}
	if b.open {
		lines = append(lines, within("  ", stylePlain, plain(b.detail), styleDim, width)...)
	}
	return lines
}

// head is the first line of what can be opened.
func head(open, picked bool, text string, style lipgloss.Style, width int) string {
	mark := "+ "
	if open {
		mark = "- "
	}
	if picked {
		style = stylePicked
	}
	return style.Render(ansi.Truncate(mark+text, width, "..."))
}

// within wraps a text behind a mark, which stands in front of its first line. A
// style never gets more than a line: it would fill the others up with spaces.
func within(mark string, markStyle lipgloss.Style, text string, style lipgloss.Style, width int) []string {
	indent := ansi.StringWidth(mark)
	wrapped := ansi.Wrap(strings.Trim(text, "\n"), max(width-indent, 1), "")
	lines := strings.Split(wrapped, "\n")
	for i, line := range lines {
		front := strings.Repeat(" ", indent)
		if i == 0 {
			front = markStyle.Render(mark)
		}
		lines[i] = front + style.Render(line)
	}
	return lines
}

func (t *tool) draw(width int, open, picked bool) []string {
	state, style := t.state()
	state = " [" + state + "]"
	whole := t.title()
	title := ansi.Truncate(whole, max(width-ansi.StringWidth(state)-2, 1), "...")
	line := head(open, picked, title, styleTool, width) + style.Render(state)
	lines := []string{ansi.Truncate(line, width, "")}
	output := strings.Trim(plain(string(t.output.data)), "\n")
	if !open {
		const last = 3
		if t.how == howStarted && output != "" {
			rows := strings.Split(output, "\n")
			for _, row := range rows[max(0, len(rows)-last):] {
				lines = append(lines, styleDim.Render(ansi.Truncate("  "+row, width, "...")))
			}
		}
		return lines
	}
	if command := strings.TrimSpace(exact(t.command)); title != whole || strings.Contains(command, "\n") {
		lines = append(lines, within("  ", stylePlain, command, styleTool, width)...)
	}
	text := output
	if t.result != nil && (!t.job || output == "") { // of a job the result has only the beginning
		text = strings.Trim(joined(t.result.Written), "\n")
	}
	if text != "" {
		lines = append(lines, within("  ", stylePlain, text, stylePlain, width)...)
	}
	for _, remark := range t.remarks() {
		lines = append(lines, within("  - ", styleDim, plain(remark), styleDim, width)...)
	}
	return lines
}

// remarks are what there is to say of a result beside its output.
func (t *tool) remarks() []string {
	r := t.result
	if r == nil {
		return nil
	}
	var remarks []string
	if n := len(r.Images); n > 0 {
		remarks = append(remarks, fmt.Sprintf("Images: %d", n))
	}
	if len(r.Files) > 0 {
		remarks = append(remarks, "Files: "+strings.Join(r.Files, ", "))
	}
	if r.Reason != "" {
		remarks = append(remarks, r.Reason)
	}
	if len(remarks) == 0 && len(r.Written) == 0 && !t.job { // a job may have written something since
		remarks = append(remarks, "No output")
	}
	return remarks
}

// joined is an output of which parts were left out, with a sign for each gap. The
// parts are made plain one by one: what is cut off at a gap could swallow the sign.
func joined(parts []string) string {
	var b strings.Builder
	for i, part := range parts {
		if i > 0 {
			b.WriteString("[...]")
			if strings.HasSuffix(parts[i-1], "\n") {
				b.WriteString("\n")
			}
		}
		b.WriteString(plain(part))
	}
	return b.String()
}

// title is a call in one line.
func (t *tool) title() string {
	command, _, more := strings.Cut(strings.TrimSpace(exact(t.command)), "\n")
	if more {
		command += " ..."
	}
	if t.name != "" {
		return strings.TrimSpace(exact(t.name) + " " + command)
	}
	return "$ " + command
}

// state says how a call is going.
func (t *tool) state() (string, lipgloss.Style) {
	text, style := t.how, styleDim
	switch t.how {
	case howStarted:
		return "running", styleBusy
	case howRunning:
		return t.call + " in the background", styleBusy
	case howEnded:
		text, style = howDone, styleGood
		if t.exit != nil && *t.exit != 0 {
			text, style = fmt.Sprintf("exit %d", *t.exit), styleBad
		} else if t.failed {
			text, style = "failed", styleBad
		}
	case howStopped:
		style = styleBad
	default:
	}
	if t.took > 0 {
		text += ", " + duration(t.took)
	}
	if t.left {
		return text + ", but " + t.call + " left something running", styleBusy
	}
	return text, style
}

// plain is text without what a terminal would obey instead of show. A reply, a
// command and its output may hold anything. Of a line that was written over again
// and again, as a progress bar, the last state counts.
func plain(text string) string {
	text = strings.ReplaceAll(ansi.Strip(text), "\r\n", "\n")
	if strings.Contains(text, "\r") {
		lines := strings.Split(text, "\n")
		for i, line := range lines {
			line = strings.TrimRight(line, "\r")
			lines[i] = line[strings.LastIndexByte(line, '\r')+1:]
		}
		text = strings.Join(lines, "\n")
	}
	text = strings.ReplaceAll(text, "\t", "    ")
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' {
			return -1
		}
		return r
	}, text)
}

// exact is a command as it runs. What a terminal would obey, or what would change the
// order of the letters, is there as a sign: left out, it could hide the rest.
func exact(text string) string {
	var b strings.Builder
	for _, r := range text {
		switch {
		case r == '\n':
			b.WriteRune(r)
		case r == '\t':
			b.WriteString("    ")
		case r < ' ':
			b.WriteRune('\u2400' + r) // the picture of that character
		case unicode.IsControl(r), unicode.Is(unicode.Bidi_Control, r):
			fmt.Fprintf(&b, "<%U>", r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// oneLine is plain text on one line.
func oneLine(text string) string { return strings.Join(strings.Fields(plain(text)), " ") }

// duration is one for people.
func duration(d time.Duration) string {
	switch {
	case d < time.Second:
		return d.Round(time.Millisecond).String()
	case d < time.Minute:
		return d.Round(100 * time.Millisecond).String()
	default:
		return d.Round(time.Second).String()
	}
}

// count is a number of tokens for people.
func count(n int64) string {
	switch {
	case n < 1000:
		return strconv.FormatInt(n, 10)
	case n < 1_000_000:
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	default:
		return fmt.Sprintf("%.2fM", float64(n)/1_000_000)
	}
}
