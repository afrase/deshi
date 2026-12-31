package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/afrase/deshi"
)

func TestScreenFitsAfterResize(t *testing.T) {
	h, _ := bakery(t)
	u := newUI(t.Context(), h, t.TempDir(), baker, nil)
	u.Init()
	u.input.SetValue(strings.Repeat("bread 🍞\n", 10) + "done")
	u.meter.known = true
	u.tell("A notice", nil)
	for _, size := range []tea.WindowSizeMsg{{Width: 100, Height: 35}, {Width: 32, Height: 9}, {Width: 16, Height: 6}, {Width: 3, Height: 1}, {Width: 80, Height: 24}} {
		u.Update(size)
		check := func(v tea.View) {
			t.Helper()
			lines := strings.Split(v.Content, "\n")
			if len(lines) != size.Height {
				t.Fatalf("%v: got %d rows", size, len(lines))
			}
			for _, line := range lines {
				if n := ansi.StringWidth(line); n > size.Width {
					t.Errorf("%v: %q is %d columns wide", size, line, n)
				}
			}
		}
		v := u.View()
		check(v)
		if c := v.Cursor; c == nil || c.X < 0 || c.X >= size.Width || c.Y < 0 || c.Y >= size.Height {
			t.Fatalf("%v: cursor %v", size, c)
		} else if size.Width >= 24 {
			line := strings.Split(ansi.Strip(v.Content), "\n")[c.Y]
			if !strings.HasPrefix(line, strings.Repeat(" ", u.pad)+"│ > done") || c.X != u.pad+8 {
				t.Errorf("%v: cursor at %v on %q", size, c, line)
			}
		}
		u.pickModel()
		check(u.View())
		u.picker = nil
	}
}

func TestActiveFolderAndScrollableHelp(t *testing.T) {
	h, _ := bakery(t)
	u := newUI(t.Context(), h, t.TempDir(), baker, nil)
	u.Init()
	u.Update(tea.WindowSizeMsg{Width: 80, Height: 9})
	u.script.take(deshi.Event{Body: deshi.Started{Folder: "/project/bakery"}})
	if shown := ansi.Strip(u.View().Content); !strings.Contains(shown, "/project/bakery") {
		t.Error(shown)
	}
	u.command("/help")
	for range 10 {
		u.View()
		u.press(tea.KeyPressMsg{Code: tea.KeyPgDown})
	}
	if shown := u.View().Content; !strings.Contains(shown, "Ending the program") {
		t.Error(shown)
	}
	u.press(tea.KeyPressMsg{Code: tea.KeyEscape})
	if u.help || u.View().Cursor == nil {
		t.Fatal("esc didn't return to the editor")
	}
}

func TestPickerKeepsExplicitEffort(t *testing.T) {
	h, server := bakery(t)
	s := show(t, h, server, deshi.Options{Effort: "high"}, nil)
	s.see("Choose a model", "› work/baker-1")
	s.keys("enter")
	s.see("New chat", "work/baker-1 · effort high")
}
