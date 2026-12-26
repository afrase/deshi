package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/afrase/deshi"
	"github.com/afrase/deshi/fake"
)

func (s *shop) skill(place, name, text string) {
	s.t.Helper()
	folder := filepath.Join(place, name)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "SKILL.md"), []byte(text), 0o600); err != nil {
		s.t.Fatal(err)
	}
}

func TestSkillsOnTheCommandLine(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	s := newShop(t)
	s.folder = filepath.Join(home, "bakery")
	own, theirs := filepath.Join(home, ".agents", "skills"), filepath.Join(s.folder, ".agents", "skills")
	if err := os.Mkdir(s.folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, errs, code := s.run("skills"); out != "" || !strings.HasPrefix(errs, "There is no skill yet: ") || code != 0 {
		t.Errorf("without any: %q, %q, exit %d", out, errs, code)
	}

	s.skill(theirs, "proof", "---\ndescription: Checks a recipe page for wrong amounts. Use before a page is published anywhere.\n---\n")
	s.skill(theirs, "glaze", "---\ndescription: Mixes a glaze.\n")
	s.skill(own, "proof", "Checks a page.")
	s.skill(own, "tidy", "Tidies \x1b[2J the shelf.")
	s.skill(own, "zest", "---\ndisable-model-invocation: true\n---\n")
	if err := os.Symlink("gone", filepath.Join(s.folder, ".claude")); err != nil {
		t.Fatal(err)
	}
	if out, errs, code := s.run("skills", "off", "tidy"); out != "" || errs != "Skills with the name tidy are off, in every folder.\n" || code != 0 {
		t.Errorf("off: %q, %q, exit %d", out, errs, code)
	}
	const list = `/glaze   (can't be used: its front matter has no closing ---)
         ~/bakery/.agents/skills/glaze
/proof   Checks a recipe page for wrong amounts. Use before a page is ...
         ~/bakery/.agents/skills/proof
/proof   (not used here: ~/bakery/.agents/skills/proof comes first)
         ~/.agents/skills/proof
/tidy    (off)
         ~/.agents/skills/tidy
/zest    (only by its name, the model isn't told of it)
         ~/.agents/skills/zest

~/bakery/.claude/skills can't be read: it is a link to nothing
`
	if out, errs, code := s.run("skills"); out != list || errs != "" || code != 0 {
		t.Errorf("the list is\n%s%s, exit %d", out, errs, code)
	}
	if out, errs, code := s.run("skills", "on", "/tidy"); errs != "Skills with the name tidy are on, in every folder.\n" || code != 0 {
		t.Errorf("on: %q, %q, exit %d", out, errs, code)
	}
	if out, _, _ := s.run("skills"); !strings.Contains(out, "/tidy    Tidies [2J the shelf.\n") {
		t.Errorf("then the list is\n%s", out)
	}
	if _, errs, code := s.run("skills", "off", "tidi"); errs != "deshi: there is no skill \"tidi\" for this folder: deshi skills lists them\n" || code != 1 {
		t.Errorf("a slip: %q, exit %d", errs, code)
	}
	for _, args := range [][]string{{"skills", "on"}, {"skills", "off", "a", "b"}, {"skills", "proof"}, {"skills", "--all"}} {
		if _, errs, code := s.run(args...); code != 2 {
			t.Errorf("%q: %q, exit %d", args, errs, code)
		}
	}
	if out, _, code := s.run("skills", "--help"); out != usage || code != 0 {
		t.Errorf("help: %q, exit %d", out, code)
	}

	// Without the switches there is the list, and why nothing of it can be used.
	file := filepath.Join(s.home, "skills.json")
	if err := os.WriteFile(file, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errs, code := s.run("skills")
	if !strings.Contains(out, "/tidy    (can't be used: nobody knows if you have turned it off: ") || !strings.HasPrefix(errs, "deshi: "+file+" can't be read: ") || code != 1 {
		t.Errorf("with a broken file: %q, %q, exit %d", out, errs, code)
	}
}

func TestOverLimit(t *testing.T) {
	skills := func(told ...string) []deshi.Skill {
		all := make([]deshi.Skill, len(told))
		for i, how := range told {
			all[i] = deshi.Skill{Name: fmt.Sprint("s", i), Told: how}
		}
		return all
	}
	off := skills("")
	off[0].Off = true
	for want, all := range map[string][]deshi.Skill{
		"": append(skills("whole", "short"), off...),
		"The list is over its limit: chats get 1 skill by name only":                                             skills("whole", "name"),
		"The list is over its limit: chats aren't told of 2: s0, s1":                                             skills("", ""),
		"The list is over its limit: chats get 2 skills by name only and aren't told of 1: s2":                   skills("name", "name", ""),
		"The list is over its limit: chats aren't told of 12: s0, s1, s2, s3, s4, s5, s6, s7, s8, s9 and 2 more": skills(make([]string, 12)...),
	} {
		if got := overLimit(all); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestByWords(t *testing.T) {
	for _, c := range []struct {
		text string
		most int
		want string
	}{{"rye bread now", 13, "rye bread now"}, {"rye bread now", 12, "rye ..."}, {"rye bread nows", 13, "rye bread ..."}, {"breadbreadbread", 10, "breadb ..."}, {"é à ü ö ê", 8, "é à ..."}} {
		if got := byWords(c.text, c.most); got != c.want {
			t.Errorf("%q in %d: %q, want %q", c.text, c.most, got, c.want)
		}
	}
}

// A prompt that begins with /NAME gives the model the text of that skill. One that is
// off says how to turn it on, and nothing is sent.
func TestAPromptNamesASkill(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	s := newShop(t, fake.Reply{fake.Text("Checked.")})
	s.connect()
	own := filepath.Join(home, ".agents", "skills")
	s.skill(own, "proof", "Look at each amount.")
	s.skill(own, "glaze", "---\n")
	out, errs, code := s.run("-p", "/proof the rye page", "--model", "work/baker-1", "--json")
	if !strings.Contains(out, `"skill":{"name":"proof","file":"`+own+`/proof/SKILL.md"}`) || code != 0 {
		t.Errorf("got %s, %s, exit %d", out, errs, code)
	}
	asked := s.server.Requests()
	if last := string(asked[len(asked)-1].Body); !strings.Contains(last, "Look at each amount.") || !strings.Contains(last, "/proof the rye page") {
		t.Errorf("the model got %s", last)
	}

	s.run("skills", "off", "proof")
	for prompt, want := range map[string]string{
		"/proof it": "deshi: the skill proof is turned off. This turns it on: deshi skills on proof\n",
		"/glaze it": "deshi: the skill glaze can't be used: its front matter has no closing ---. The skill is in " + own + "/glaze/SKILL.md\n",
	} {
		if out, errs, code := s.run("-p", prompt, "--model", "work/baker-1"); out != "" || !strings.HasSuffix(errs, "\n"+want) || code != 1 {
			t.Errorf("%s: %q, %q, exit %d", prompt, out, errs, code)
		}
	}
	if n := len(s.server.Requests()); n != len(asked) {
		t.Errorf("%d requests more were sent", n-len(asked))
	}
}
