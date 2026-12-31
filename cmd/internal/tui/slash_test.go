package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/afrase/deshi/fake"
)

func TestSlashMenu(t *testing.T) {
	h, server := bakery(t)
	s := show(t, h, server, baker, nil)
	s.see("New chat")
	s.program.Send(tea.KeyPressMsg{Code: '/', Text: "/"})
	s.see("› /model", "/continue", "tab complete")
	s.keys("down")
	s.see("› /effort")
	s.keys("up", "enter")
	s.see("Choose a model", "work/baker-2")
	s.keys("esc")
	s.program.Send(tea.PasteMsg{Content: "/co"})
	if shown := s.see("› /compact", "/continue"); strings.Contains(shown, "/jobs") {
		t.Error(shown)
	}
	s.keys("down", "tab")
	s.see("> /continue ", "enter send")
	s.keys("ctrl+c")
	s.program.Send(tea.PasteMsg{Content: "/hel"})
	s.see("› /help")
	s.keys("esc")
	s.see("> /hel", "enter send")
	s.enter("p")
	s.see("Ending the program")
	if all, err := h.List(t.Context(), ""); err != nil || len(all) != 0 {
		t.Errorf("browsing commands made %d chats: %v", len(all), err)
	}
}

func TestSlashMenuUsesResumedFolder(t *testing.T) {
	h, server := bakery(t, fake.Reply{fake.Text("Ready.")}, fake.Reply{fake.Text("Checked.")})
	folder := t.TempDir()
	for name, settings := range map[string]string{"proof": "disable-model-invocation: true", "private": "user-invocable: false", "paused": ""} {
		dir := filepath.Join(folder, ".agents", "skills", name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		data := "---\nname: " + name + "\ndescription: Check a recipe.\n" + settings + "\n---\nWeigh the flour.\n"
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.TurnSkill("paused", false); err != nil {
		t.Fatal(err)
	}
	chat, err := h.Create(t.Context(), folder, baker)
	if err != nil {
		t.Fatal(err)
	}
	play(t, chat, "Hello")
	s := show(t, h, server, baker, chat)
	if shown := s.see("Ready."); strings.Contains(shown, "Ask deshi") {
		t.Error(shown)
	}
	s.program.Send(tea.PasteMsg{Content: "/p"})
	if shown := s.see("› /proof", "Skill · Check a recipe."); strings.Contains(shown, "/paused") || strings.Contains(shown, "/private") {
		t.Error(shown)
	}
	s.keys("enter")
	s.see("> /proof ", "enter send")
	s.enter("the bread")
	s.see("> /proof the bread", "With the skill proof", "Checked.")
}

func TestSlashMenuFitsAndIgnoresLateSkills(t *testing.T) {
	h, _ := bakery(t)
	u := newUI(t.Context(), h, t.TempDir(), baker, nil)
	u.Init()
	u.Update(tea.WindowSizeMsg{Width: 28, Height: 8})
	u.Update(tea.PasteMsg{Content: "/"})
	old := u.slash
	u.press(tea.KeyPressMsg{Code: tea.KeyUp})
	v := u.View()
	if !strings.Contains(ansi.Strip(v.Content), "› /quit") || strings.Count(v.Content, "\n") != 7 || v.Cursor == nil {
		t.Error(v.Content)
	}
	u.press(tea.KeyPressMsg{Code: tea.KeyEscape})
	u.Update(slashSkills{menu: old, skills: []choice{{name: "/proof"}}})
	if u.showSlash() || u.input.Value() != "/" {
		t.Error("dismissed menu came back or lost input")
	}
	for _, text := range []string{"why /model", "/model work/baker-1", "/tmp/subdir", "/new ideas", "/new\nideas"} {
		u.input.Reset()
		u.Update(tea.PasteMsg{Content: text})
		if u.showSlash() {
			t.Errorf("menu for %q", text)
		}
	}
}

func TestPlaceholderOnlyBeforeFirstMessage(t *testing.T) {
	h, server := bakery(t, fake.Reply{fake.Text("Baked.")})
	s := show(t, h, server, baker, nil)
	s.see("Ask deshi to do something")
	s.enter("Bake")
	if shown := s.see("Baked.", "ready"); strings.Contains(shown, "Ask deshi") {
		t.Error(shown)
	}
	s.enter("/new")
	s.see("Ask deshi to do something")
}

func TestDismissSlashDuringTurn(t *testing.T) {
	more := make(chan struct{})
	t.Cleanup(func() { close(more) })
	h, server := bakery(t, fake.Reply{fake.Text("Baking"), fake.Silence(more)})
	s := show(t, h, server, baker, nil)
	s.enter("Bake")
	s.see("Baking", "working")
	s.program.Send(tea.PasteMsg{Content: "/"})
	s.see("esc dismiss")
	s.keys("esc")
	s.see("> /", "working", "esc stop")
	s.keys("esc")
	s.see("The turn was stopped")
}
