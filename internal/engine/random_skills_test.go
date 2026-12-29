package engine

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/notes"
	"github.com/afrase/deshi/internal/skills"
	"github.com/afrase/deshi/internal/view"
)

// changeSkills has skills come, change and go, and be out of reach for a while. The
// first word of a description is the state of its skill, so that a note says it too.
func (p *player) changeSkills() {
	if p.chance(60) {
		return
	}
	// The least has no room for the last lines, but for the names of all that are gone.
	p.space = []int{140, 600, notes.MaxSkillList}[p.rng.IntN(3)]
	seen := &notes.SkillsSeen{Away: p.chance(20)}
	for _, place := range []string{"/src/bakery/.agents/skills", "/ida/.agents/skills"} {
		for i := range 5 {
			if p.chance(40) {
				continue
			}
			name := fmt.Sprintf("loaf%d", i)
			f := skills.Found{
				Skill: skills.Skill{Name: name, File: place + "/" + name + "/SKILL.md", Place: skills.Place{Folder: place}},
				State: fmt.Sprintf("%.4s%d-%d", place, i, p.rng.IntN(3)),
			}
			f.Description = f.State + strings.Repeat(" rye", p.rng.IntN(60))
			if j := slices.IndexFunc(seen.Found, func(other skills.Found) bool { return other.Name == name }); j >= 0 {
				f.HiddenBy = seen.Found[j].File
			}
			f.Off, f.OnlyUser = p.chance(10), p.chance(10)
			seen.Found = append(seen.Found, f)
		}
	}
	p.skills = seen
}

// tellSkills adds what is new of the skills. Then the model knows no other state of
// any than the one that is there, and a second look gives no more to tell.
func (p *player) tellSkills(in *log.Input) {
	p.t.Helper()
	note, told := notes.SkillsNote(notes.KnownOn(p.records), p.skills, p.space)
	if note == "" {
		return
	}
	in.Notes, in.Told = append([]string{note}, in.Notes...), &log.Told{Skills: told}
	k := notes.KnownOn(view.With(p.records, *in))
	if again, _ := notes.SkillsNote(k, p.skills, p.space); again != "" {
		p.t.Fatalf("after\n%s\nit is told\n%s", note, again)
	}
	left := maps.Clone(k.Skills)
	for _, line := range notes.FitSkills(p.skills.Found, p.space).Lines {
		if state, ok := left[line.Name]; (ok || line.Label != "") && state != line.State {
			p.t.Fatalf("the model knows %q of %s, not %q", state, line.Name, line.State)
		}
		delete(left, line.Name)
	}
	if len(left) > 0 && !p.skills.Away {
		p.t.Fatalf("the model still knows %v", left)
	}
}

var skillLines = regexp.MustCompile(`(?m)^(?:- (\w+)(?:: (\S+).*)?|No longer available: (.*))$`)

// checkSkills reads the notes that count as the model does. What the log says of them
// is the same.
func (p *player) checkSkills() {
	p.t.Helper()
	knows := map[string]string{}
	rules, cut := false, false
	var named []string
	for _, r := range p.path {
		switch b := r.Body.(type) {
		case log.Compact:
			clear(knows)
			rules, cut = false, true
		case log.Input:
			for _, note := range b.Notes {
				if name, ok := strings.CutPrefix(note, `<note kind="skill" name="`); ok {
					name, _, _ = strings.Cut(name, `"`)
					named = append(slices.DeleteFunc(named, func(other string) bool { return other == name }), name)
					continue
				}
				note, ok := strings.CutPrefix(strings.TrimSuffix(note, "</note>"), `<note kind="skills">`)
				if !ok {
					continue
				}
				for _, line := range skillLines.FindAllStringSubmatch(note, -1) {
					if line[1] != "" {
						knows[line[1]] = line[2] // "" if the note has only its name
						if strings.Contains(note, skillsText) == rules {
							p.t.Fatalf("the model had the first text: %v. Then it gets\n%s", rules, note)
						}
						continue
					}
					for name := range strings.SplitSeq(line[3], ", ") {
						if _, ok := knows[name]; !ok {
							p.t.Fatalf("%s is gone, and the model never knew it:\n%s", name, note)
						}
						delete(knows, name)
					}
				}
				rules = rules || strings.Contains(note, skillsText)
				if strings.Contains(note, forgotText) != cut {
					p.t.Fatalf("the chat was cut down: %v. Then the model gets\n%s", cut, note)
				}
				cut = false
			}
		default:
		}
	}
	k := notes.KnownOn(p.records)
	same := maps.EqualFunc(k.Skills, knows, func(state, said string) bool { return said == "" || said == state })
	if !slices.Equal(k.Named, named) {
		p.t.Fatalf("by the log the user has named %q, by the notes %q", k.Named, named)
	}
	if !same || k.Rules != rules || k.Forgot != cut {
		p.t.Fatalf("by the log the model knows %+v, by the notes %v, %v, %v", k, knows, rules, cut)
	}
}
