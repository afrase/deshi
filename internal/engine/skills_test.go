package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeSkill makes a skill in a folder of skills and gives its file.
func writeSkill(t *testing.T, place, name, text string) string {
	t.Helper()
	file := filepath.Join(place, name, "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

// homeWithSkills gives the test a home folder of its own, and the place there.
func homeWithSkills(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	return filepath.Join(home, ".agents", "skills")
}

func TestSkills(t *testing.T) {
	own := homeWithSkills(t)
	b := newBakery(t, nil)
	folder, err := filepath.EvalSymlinks(b.folder)
	b.must(err)
	theirs := filepath.Join(folder, ".agents", "skills")
	writeSkill(t, filepath.Join(folder, ".claude", "skills"), "other", "Hidden.")
	writeSkill(t, filepath.Join(filepath.Dir(filepath.Dir(own)), ".codex", "skills"), "own-other", "Hidden.")
	tidy := writeSkill(t, own, "tidy", "---\ndescription: Tidies up.\nargument-hint: [shelf]\n---\n")
	hidden := writeSkill(t, own, "proof", "Checks a page.")
	proof := writeSkill(t, theirs, "proof", "---\ndescription: Checks a recipe.\ndisable-model-invocation: true\n---\n")
	glaze := writeSkill(t, theirs, "glaze", "---\n")

	places, err := b.SkillPlaces(b.folder)
	b.must(err)
	var got []string
	for _, p := range places {
		got = append(got, fmt.Sprintf("%s project=%v shared=%v %v", p.Folder, p.Project, p.Shared, p.Err))
	}
	want := []string{
		theirs + " project=true shared=true <nil>", own + " project=false shared=true <nil>",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("the places are\n%s", strings.Join(got, "\n"))
	}

	b.must(b.TurnSkill("tidy", false))
	all, err := b.Skills(b.folder)
	b.must(err)
	if len(all) != 4 {
		t.Fatal("expected only shared skills")
	}
	ours, users := places[0], places[1]
	for i, want := range []Skill{
		{Name: "glaze", File: glaze, Place: ours},
		{Name: "proof", Description: "Checks a recipe.", File: proof, Place: ours, OnlyUser: true},
		{Name: "proof", Description: "Checks a page.", File: hidden, Place: users, HiddenBy: proof},
		{Name: "tidy", Description: "Tidies up.", Hint: "[shelf]", File: tidy, Place: users, Off: true},
	} {
		if i == 0 {
			if all[0].Err == nil || all[0].Err.Error() != "its front matter has no closing ---" {
				t.Errorf("the error is %v", all[0].Err)
			}
			all[0].Err = nil
		}
		if all[i] != want {
			t.Errorf("got  %+v\nwant %+v", all[i], want)
		}
	}
	b.must(b.TurnSkill("tidy", true))
	if all, err = b.Skills(""); err != nil || len(all) != 2 || all[1].Off || all[1].Told != "whole" || !all[0].ForModel() {
		t.Errorf("the user's own are %+v, %v", all, err)
	}

	// Nobody knows what is off, so nothing can be used.
	b.must(os.WriteFile(filepath.Join(b.config.Home, "skills.json"), []byte("{"), 0o600))
	all, err = b.Skills("")
	if err == nil || len(all) != 2 || all[0].ForUser() || all[1].ForModel() || all[1].Told != "" {
		t.Errorf("without the switches there are %+v, %v", all, err)
	}
}

// The page shows what a chat with a large window is told of each.
func TestSkillsThatHaveNoRoom(t *testing.T) {
	own := homeWithSkills(t)
	for i := range 1200 {
		writeSkill(t, own, fmt.Sprintf("a-loaf-of-rye-%04d", i), "Bakes one.")
	}
	b := newBakery(t, nil)
	all, err := b.Skills("")
	b.must(err)
	if len(all) != 1200 || all[0].Told != "name" || all[1199].Told != "" || !all[1199].ForUser() {
		t.Errorf("of %d the first is told as %q, the last as %q", len(all), all[0].Told, all[1199].Told)
	}
}

func TestSkillError(t *testing.T) {
	off := &SkillError{Name: "proof", Off: true}
	broken := &SkillError{Name: "proof", Err: os.ErrInvalid}
	if off.Error() != "the skill proof is turned off" || broken.Error() != "the skill proof can't be used: invalid argument" || !errors.Is(broken, os.ErrInvalid) {
		t.Errorf("got %q, %q", off, broken)
	}
}
