package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
)

const helpText = `Keys
  enter             send, or steer the turn that runs
  shift+enter       a new line, as alt+enter and ctrl+j
  esc               stop the turn
  up, down          scroll, from the first or last line of the input
  pgup, pgdown      scroll by a page; ctrl+end goes to the end
  tab               pick a tool call or other line with + in the chat:
                    up and down move, enter opens and closes, esc goes back
  ctrl+o            open or close all of them
  ctrl+c            empty the input, stop the turn, or twice: end the program

Commands
  /model [CONNECTION/MODEL]   pick the model
  /effort [LEVEL]             pick the effort
  /resume                     go on in another chat
  /new                        begin a new chat in the first folder
  /jobs                       show or stop what runs in the background
  /compact [HINT]             make the chat shorter; HINT says what to keep
  /continue                   go on after a failure or a stop
  /help, /quit

Any other /NAME gives the model the skill of that name.
Ending the program stops all that still runs.`

func (u *ui) press(k tea.KeyPressMsg) tea.Cmd {
	name := k.String()
	if name == "ctrl+c" {
		return u.leave()
	}
	u.leaving = false
	if u.picker != nil {
		p := u.picker
		cmd, done := p.press(k)
		if done && u.picker == p { // else it opened the next one
			u.picker = nil
		}
		return cmd
	}
	if u.help {
		switch name {
		case "up":
			u.helpTop--
		case "down":
			u.helpTop++
		case "pgup":
			u.helpTop -= max(1, u.room-1)
		case "pgdown":
			u.helpTop += max(1, u.room-1)
		default:
			u.help, u.helpTop = false, 0
		}
		return nil
	}

	switch name {
	case "pgup":
		u.scroll(-max(u.room-1, 1))
	case "pgdown":
		u.scroll(max(u.room-1, 1))
	case "ctrl+home":
		u.top, u.loose = 0, true
	case "ctrl+end":
		u.loose = false
	case "ctrl+o":
		u.openAll()
	case "tab":
		u.browse()
	default:
		if u.browsing {
			u.move(name)
			return nil
		}
		return u.edit(k)
	}
	return nil
}

// edit takes a key for the input.
func (u *ui) edit(k tea.KeyPressMsg) tea.Cmd {
	switch k.String() {
	case "enter":
		return u.enter()
	case "esc":
		if u.chat != nil && (u.script.running || len(u.sending) > 0) {
			return u.interrupt()
		}
		u.tell("", nil)
		return nil
	case "up": // terminals send these for the wheel too
		if u.input.Line() == 0 && u.input.LineInfo().RowOffset == 0 {
			u.scroll(-1)
			return nil
		}
	case "down":
		if info := u.input.LineInfo(); u.input.Line() == u.input.LineCount()-1 && info.RowOffset >= info.Height-1 {
			u.scroll(1)
			return nil
		}
	default:
	}
	return u.write(k)
}

// leave is Ctrl+C. It never ends the program at once, since that would stop all
// that runs.
func (u *ui) leave() tea.Cmd {
	switch {
	case u.leaving:
		return tea.Quit
	case u.picker != nil:
		u.picker = nil
	case strings.TrimSpace(u.input.Value()) != "":
		u.input.Reset()
	case u.chat != nil && u.script.running:
		return u.interrupt()
	default:
		u.leaving = true
		text := "Ctrl+C again ends the program"
		if n := len(u.script.jobs()); n > 0 {
			text += fmt.Sprintf(" and stops what runs in the background (%d)", n)
		}
		u.tell(text, nil)
	}
	return nil
}

func (u *ui) enter() tea.Cmd {
	text := strings.TrimSpace(u.input.Value())
	switch {
	case text == "":
		return nil
	case u.opening:
		u.tell("The chat isn't open yet", nil)
		return nil
	}
	if cmd, ok := u.command(text); ok {
		u.input.Reset()
		return cmd
	}
	if u.chat == nil && u.picked.Model == "" {
		u.pickModel() // the text stays in the input
		return nil
	}
	if u.chat == nil {
		// The file may be another one than when the screen named its servers.
		if now := projectServers(u.harness, u.folder); now != u.servers {
			u.servers = now
			u.tell("The project's .mcp.json has changed. Look at the file, since this shows only a part of it. Enter sends the message all the same", nil)
			return nil // the text stays in the input
		}
	}
	if u.chat != nil && u.stream == nil {
		u.tell("The chat can't be followed any more. End the program and resume the chat", nil)
		return nil
	}
	u.input.Reset()
	return u.say(text)
}

// scroll moves what is shown of the chat. At its end it follows what comes in.
func (u *ui) scroll(lines int) {
	last := max(u.length()-u.room, 0)
	if !u.loose {
		u.top = last
	}
	u.top = max(min(u.top+lines, last), 0)
	u.loose = u.top < last
}

// length is how many lines the chat has.
func (u *ui) length() int {
	n := 0
	for _, b := range u.script.blocks {
		n += len(b.lines(u.width, b == u.shownCursor()))
	}
	return n
}

// shownCursor is the block to mark, nil for none.
func (u *ui) shownCursor() *block {
	if !u.browsing {
		return nil
	}
	return u.cursor
}

func (u *ui) openable() []*block {
	return slices.DeleteFunc(slices.Clone(u.script.blocks), func(b *block) bool { return !b.opens() })
}

// browse gives the keys to the chat, or back to the input.
func (u *ui) browse() {
	blocks := u.openable()
	if u.browsing || len(blocks) == 0 {
		u.browsing = false
		return
	}
	u.browsing = true
	if !slices.Contains(blocks, u.cursor) {
		u.cursor = blocks[len(blocks)-1]
	}
	u.reveal(u.cursor)
}

func (u *ui) move(name string) {
	blocks := u.openable()
	at := slices.Index(blocks, u.cursor)
	switch name {
	case "esc", "q":
		u.browsing = false
		return
	case "up", "k":
		at--
	case "down", "j":
		at++
	case "enter", "space":
		if at >= 0 {
			u.cursor.toggle(!u.cursor.open)
		}
	default:
		return
	}
	if len(blocks) == 0 {
		u.browsing = false
		return
	}
	u.cursor = blocks[max(0, min(at, len(blocks)-1))]
	u.reveal(u.cursor)
}

func (b *block) toggle(open bool) { b.open, b.drawn = open, drawing{} }

// openAll opens all that can be opened, or closes it if something is open.
func (u *ui) openAll() {
	blocks := u.openable()
	open := !slices.ContainsFunc(blocks, func(b *block) bool { return b.open })
	for _, b := range blocks {
		b.toggle(open)
	}
}

// reveal scrolls as little as it takes to show the beginning of a block, and as much
// of the rest as there is room for.
func (u *ui) reveal(b *block) {
	from := 0
	for _, other := range u.script.blocks {
		if other == b {
			break
		}
		from += len(other.lines(u.width, false))
	}
	last := max(u.length()-u.room, 0)
	if !u.loose {
		u.top = last
	}
	size := min(len(b.lines(u.width, true)), u.room)
	u.top = min(max(u.top, from+size-u.room), from, last)
	u.loose = u.top < last
}
