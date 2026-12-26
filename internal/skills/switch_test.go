package skills

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func contents(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	must(t, err)
	return strings.Join(strings.Fields(string(data)), "")
}

func TestTurn(t *testing.T) {
	top := tree(t, map[string]string{"shop/.agents/skills/proof/SKILL.md": "", "home/.agents/skills/proof/SKILL.md": "", "home/.agents/skills/glaze/SKILL.md": ""})
	s := newStore(t, top)
	must(t, s.Turn("proof", true))
	if _, err := os.Stat(s.Path()); !os.IsNotExist(err) {
		t.Errorf("one that is on made a file: %v", err)
	}
	must(t, os.MkdirAll(filepath.Dir(s.Path()), 0o700))
	must(t, os.WriteFile(s.Path(), []byte(`{"note": [1.50], "skills": {"tidy": true, "whisk": false}, "z": {}}`), 0o600))
	must(t, s.Turn("proof", false))
	if got := contents(t, s.Path()); got != `{"note":[1.50],"skills":{"tidy":true,"whisk":false,"proof":false},"z":{}}` {
		t.Errorf("the file has %s", got)
	}
	// It is by name, so it turns off both, and still says which one comes first.
	want(t, "off", told(top, list(t, s, top+"/shop")),
		"proof: shop/.agents/skills/proof, off", "glaze: home/.agents/skills/glaze",
		"proof: home/.agents/skills/proof, hidden by shop/.agents/skills/proof, off",
	)
	for _, name := range []string{"proof", "whisk", "tidy", "nobody"} {
		must(t, s.Turn(name, true))
	}
	if got := contents(t, s.Path()); got != `{"note":[1.50],"skills":{},"z":{}}` {
		t.Errorf("then the file has %s", got)
	}
	for _, name := range []string{"", "a b", "a/b", "a\n", strings.Repeat("a", 65)} {
		wantError(t, s.Turn(name, false), "can't be a skill's name")
	}
}

// Some keep such files elsewhere, with a link to them here.
func TestTheSwitchesAreALink(t *testing.T) {
	top := tree(t, map[string]string{"dotfiles/skills.json": "{}", "deshi/skills.json": "-> ../dotfiles/skills.json"})
	s := New(top+"/deshi", "")
	must(t, s.Turn("proof", false))
	if got := contents(t, top+"/dotfiles/skills.json"); got != `{"skills":{"proof":false}}` {
		t.Errorf("the file has %s", got)
	}
	if to, err := os.Readlink(s.Path()); err != nil || to != "../dotfiles/skills.json" {
		t.Errorf("the link leads to %q, %v", to, err)
	}
}

func TestTheSwitchesCantBeRead(t *testing.T) {
	top := tree(t, map[string]string{"home/.agents/skills/proof/SKILL.md": "", "home/.agents/skills/glaze/SKILL.md": "---"})
	for text, words := range map[string]string{
		"{\n\"skills\"":                  "line 2 is not JSON",
		`[]`:                             "it is not a JSON object",
		`{"skills": ["proof"]}`:          `"skills" in it is not a JSON object`,
		`{"skills": {"proof": "off"}}`:   `"proof" in its "skills" has to be true or false`,
		`-> gone.json`:                   "it is a link to nothing",
		strings.Repeat(" ", maxSwitches): "",
	} {
		s := newStore(t, top)
		folder, name := filepath.Split(s.Path())
		if words == "" {
			text, words = text+"{}", "larger than 1024 KB"
		}
		put(t, folder, name, text)
		all, _, err := s.List("")
		wantError(t, err, s.Path()+" can't be read: ")
		wantError(t, err, words)
		if len(all) != 2 || !all[1].Away || all[0].Away {
			t.Fatalf("got %+v", all)
		}
		wantError(t, all[0].Err, "no closing ---")
		wantError(t, all[1].Err, "nobody knows if you have turned it off: "+s.Path()+" can't be read: ")
		wantError(t, s.Turn("proof", true), words)
		if strings.HasPrefix(text, "->") {
			continue
		}
		if got, err := os.ReadFile(s.Path()); err != nil || string(got) != text {
			t.Errorf("the file is now %.50s, %v", got, err)
		}
	}
}

// Two programs may each have a store, and neither loses what the other has said.
func TestTurnAtOnce(t *testing.T) {
	home := t.TempDir()
	var wait sync.WaitGroup
	for i := range 20 {
		s := New(home, "")
		wait.Go(func() {
			if err := s.Turn("loaf-"+strconv.Itoa(i), false); err != nil {
				t.Error(err)
			}
		})
	}
	wait.Wait()
	off, err := New(home, "").off()
	if err != nil || len(off) != 20 {
		t.Errorf("%d are off, %v", len(off), err)
	}
}
