package skills

import (
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestList(t *testing.T) {
	top := tree(t, map[string]string{
		"shop/.git/":                              "",
		"shop/oven/.claude/skills/heat/SKILL.md":  "",
		"shop/.agents/skills/proof/SKILL.md":      "",
		"shop/.agents/skills/b/SKILL.md":          "---\nname: apron\n---\n",
		"shop/.agents/skills/group/deep/SKILL.md": "", "shop/.agents/skills/single.md": "x", "shop/.agents/skills/.hidden/SKILL.md": "",
		"shop/.agents/skills/empty/":         "",
		"shop/.claude/skills/proof/SKILL.md": "",
		"home/.agents/skills/proof/SKILL.md": "", "home/.agents/skills/glaze/SKILL.md": "---\nname: glaze",
		"home/.claude/skills/glaze/SKILL.md": "", "home/.claude/skills/heat/SKILL.md": "",
	})
	s := newStore(t, top)
	want(t, "all", told(top, list(t, s, top+"/shop/oven")),
		"heat: shop/oven/.claude/skills/heat",
		"apron: shop/.agents/skills/b",
		"proof: shop/.agents/skills/proof",
		"proof: shop/.claude/skills/proof, hidden by shop/.agents/skills/proof",
		"glaze: home/.agents/skills/glaze, its front matter has no closing ---",
		"proof: home/.agents/skills/proof, hidden by shop/.agents/skills/proof",
		"glaze: home/.claude/skills/glaze", // the other one can't be used, so it hides none
		"heat: home/.claude/skills/heat, hidden by shop/oven/.claude/skills/heat",
	)
	all, places, err := s.List(top + "/gone")
	if err == nil || len(all) != 4 || len(places) != 2 {
		t.Errorf("a folder that is gone gave %d skills in %d places, %v", len(all), len(places), err)
	}
}

func TestLinks(t *testing.T) {
	top := tree(t, map[string]string{
		"else/sift/SKILL.md": "", "else/notes.txt": "---\ndescription: secret\n---\n", "else/knead/SKILL.md": "",
		"shop/.agents/skills/sift":           "-> ../../../else/sift",
		"shop/.agents/skills/knead/SKILL.md": "-> TOP/else/knead/SKILL.md",
		"shop/.agents/skills/spy/SKILL.md":   "-> TOP/else/notes.txt",
		"shop/.agents/skills/gone":           "-> TOP/away/gone",
		"shop/.agents/skills/lost/SKILL.md":  "-> TOP/away/SKILL.md",
		"shop/.agents/skills/round":          "-> round",
		"shop/.agents/skills/text":           "-> TOP/else/notes.txt",
		"shop/.claude/skills":                "-> ../.agents/skills",
		"home/.claude/skills/sift":           "-> TOP/else/sift",
	})
	want(t, "links", told(top, list(t, newStore(t, top), top+"/shop")),
		"gone: shop/.agents/skills/gone, it can't be read: it is a link to nothing, away",
		"knead: shop/.agents/skills/knead",
		"lost: shop/.agents/skills/lost, it can't be read: it is a link to nothing, away",
		"round: shop/.agents/skills/round, it can't be read: too many levels of symbolic links, away",
		"sift: shop/.agents/skills/sift",
		"spy: shop/.agents/skills/spy, its SKILL.md is a link to a file with another name",
		// Nobody knows that these are the same.
		"gone: shop/.claude/skills/gone, it can't be read: it is a link to nothing, away",
		"lost: shop/.claude/skills/lost, it can't be read: it is a link to nothing, away",
		"round: shop/.claude/skills/round, it can't be read: too many levels of symbolic links, away",
	)
}

func TestFilesThatCantBeUsed(t *testing.T) {
	top := tree(t, map[string]string{
		"home/.agents/skills/a/SKILL.md/": "", "home/.agents/skills/b/": "",
		"home/.agents/skills/c/SKILL.md":         strings.Repeat("x", maxFile),
		"home/.agents/skills/d/SKILL.md":         strings.Repeat("x", maxFile+1),
		"home/.agents/skills/e/SKILL.md":         "---\nuser-invocable: maybe\n---\n",
		"home/.agents/skills/Page Rye/SKILL.md":  "---\nname: also bad\n---\n",
		"home/.agents/skills/Page Oat/SKILL.md":  "---\nname: oat\n---\n",
		"home/.agents/skills/not-text/SKILL.md":  "---\ndescription: a\x00b\xffc\n---\n\xfe",
		"home/.agents/skills/locked/SKILL.md":    "",
		"home/.agents/skills/no-front/SKILL.md":  "# Rolls\n",
		"home/.agents/skills/two/names/SKILL.md": "",
	})
	must(t, unix.Mkfifo(top+"/home/.agents/skills/b/SKILL.md", 0o600)) // it would wait for ever
	locked := []string{"locked: home/.agents/skills/locked, it can't be read: permission denied, away"}
	if os.Getuid() == 0 {
		locked = []string{"locked: home/.agents/skills/locked"}
	}
	must(t, os.Chmod(top+"/home/.agents/skills/locked/SKILL.md", 0))
	s := newStore(t, top)
	all := list(t, s, "")
	want(t, "files", told(top, all), append(append([]string{
		"Page Rye: home/.agents/skills/Page Rye, neither its front matter nor its folder has a name that can be used: up to 64 characters, without spaces and /",
		"a: home/.agents/skills/a, its SKILL.md is not a plain file",
		"b: home/.agents/skills/b, its SKILL.md is not a plain file",
		"c: home/.agents/skills/c",
		"d: home/.agents/skills/d, its SKILL.md is larger than 1 MB",
		"e: home/.agents/skills/e, user-invocable in its front matter has to be true or false, on a line that begins with it",
	}, locked...), "no-front: home/.agents/skills/no-front", "not-text: home/.agents/skills/not-text", "oat: home/.agents/skills/Page Oat")...)
	if got := all[len(all)-2]; got.Description != "a\uFFFDb\uFFFDc" || got.Text != "\uFFFD" {
		t.Errorf("of what is no text there is %q, %q", got.Description, got.Text)
	}
}

func TestState(t *testing.T) {
	top := tree(t, map[string]string{"shop/.agents/skills/proof/SKILL.md": "", "home/.agents/skills/proof/SKILL.md": ""})
	s := newStore(t, top)
	states := func() [2]string {
		all := list(t, s, top+"/shop")
		return [2]string{all[0].State, all[1].State}
	}
	before := states()
	if before[0] == "" || before[0] == before[1] || states() != before {
		t.Errorf("two files with one text have the states %q", before)
	}
	put(t, top, "shop/.agents/skills/proof/SKILL.md", "---\ndescription: Bakes.\n---\nMore.")
	if after := states(); after[0] == before[0] || after[1] != before[1] {
		t.Errorf("%q became %q", before, after)
	}
}

func TestWhoMayUseIt(t *testing.T) {
	base := Skill{Name: "proof"}
	off, hidden, broken, onlyUser, onlyModel := base, base, base, base, base
	off.Off, hidden.HiddenBy, broken.Err, onlyUser.OnlyUser, onlyModel.OnlyModel = true, "x", os.ErrInvalid, true, true
	for what, c := range map[string]struct {
		skill       Skill
		user, model bool
	}{
		"plain": {base, true, true}, "off": {off, false, false}, "hidden": {hidden, false, false}, "broken": {broken, false, false},
		"only the user": {onlyUser, true, false}, "only the model": {onlyModel, false, true},
	} {
		if user, model := c.skill.ForUser(), c.skill.ForModel(); user != c.user || model != c.model {
			t.Errorf("%s: the user %v, the model %v", what, user, model)
		}
	}
}
