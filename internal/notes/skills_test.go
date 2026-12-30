package notes

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/skills"
)

const goneSkills = "<skills>\nNo longer available: "

// listed is the first note on skills with these lines, as the model gets it.
func listedSkills(lines string) string {
	return "<skills>\n" + skillsText + "\n" + lines + "\n</skills>"
}

func changedSkills(lines string) string {
	return "<skills>\n" + newSkillsText + "\n" + lines + "\n</skills>"
}

func inPlace(place, lines string) string { return skillHeading(place) + "\n" + lines }

func TestSkillsNote(t *testing.T) {
	if strings.Contains(skillsText, "must") || !strings.Contains(skillsText, "when useful") {
		t.Fatal("automatic skills should be optional")
	}
	const near, far = "/bakery/.agents/skills", "/ida/.agents/skills"
	skill := func(place, name, about string) skills.Found {
		return skills.Found{
			Skill: skills.Skill{Name: name, Description: about, File: place + "/" + name + "/SKILL.md", Place: skills.Place{Folder: place}},
			State: place + about,
		}
	}
	proof, edited, mine, tidy := skill(near, "proof", "Checks."), skill(near, "proof", "Checks it all."), skill(far, "proof", "Checks."), skill(far, "tidy", "Tidies.")
	but := func(f skills.Found, change func(*skills.Found)) skills.Found {
		change(&f)
		return f
	}
	off := but(proof, func(f *skills.Found) { f.Off = true })
	broken := but(proof, func(f *skills.Found) { f.Err = errors.New("no fence") })
	away := but(proof, func(f *skills.Found) { f.Err, f.Away = errors.New("no disk"), true })
	user := but(proof, func(f *skills.Found) { f.OnlyUser = true })
	hidden := but(mine, func(f *skills.Found) { f.HiddenBy = proof.File })
	sees := func(found ...skills.Found) *SkillsSeen { return &SkillsSeen{Found: found} }
	partly := func(found ...skills.Found) *SkillsSeen { return &SkillsSeen{Found: found, Away: true} }
	knows := func(found ...skills.Found) Known {
		k := Known{Skills: map[string]string{}, Rules: true}
		for _, f := range found {
			k.Skills[f.Name] = f.State
		}
		return k
	}
	const checks, tidies = "- proof: Checks.", "- tidy: Tidies."
	for name, c := range map[string]struct {
		k    Known
		seen *SkillsSeen
		note string
		told string
	}{
		"nobody has looked":             {knows(proof), nil, "", ""},
		"there are none":                {Known{}, sees(), "", ""},
		"none after a compaction":       {Known{Forgot: true}, sees(user), "", ""},
		"the first ones":                {Known{}, sees(proof, tidy), listedSkills(inPlace(near, checks) + "\n" + inPlace(far, tidies)), "proof tidy"},
		"nothing is new":                {knows(proof, tidy), sees(proof, tidy), "", ""},
		"a new one":                     {knows(proof), sees(proof, tidy), changedSkills(inPlace(far, tidies)), "tidy"},
		"its text is another":           {knows(proof, tidy), sees(edited, tidy), changedSkills(inPlace(near, "- proof: Checks it all.")), "proof"},
		"its place is another":          {knows(proof), sees(mine), changedSkills(inPlace(far, checks)), "proof"},
		"another one of that name":      {knows(proof), sees(broken, mine), changedSkills(inPlace(far, checks)), "proof"},
		"one is gone":                   {knows(proof, tidy), sees(tidy), goneSkills + "proof\n</skills>", "-proof"},
		"all are gone":                  {knows(proof, tidy), sees(), goneSkills + "proof, tidy\n</skills>", "-proof -tidy"},
		"one is off":                    {knows(proof), sees(off, hidden), goneSkills + "proof\n</skills>", "-proof"},
		"one is broken":                 {knows(proof), sees(broken), goneSkills + "proof\n</skills>", "-proof"},
		"one is only for the user":      {knows(proof), sees(user), goneSkills + "proof\n</skills>", "-proof"},
		"one goes and one comes":        {knows(proof), sees(tidy), changedSkills(inPlace(far, tidies) + "\nNo longer available: proof"), "-proof tidy"},
		"one can't be read now":         {knows(proof), partly(away), "", ""},
		"a place can't be read now":     {knows(proof, tidy), partly(tidy), "", ""},
		"nor can another one's":         {knows(proof, tidy), partly(off), goneSkills + "proof\n</skills>", "-proof"},
		"after a compaction":            {Known{Forgot: true}, sees(proof), listedSkills(inPlace(near, checks) + "\n" + forgotText), "proof"},
		"new ones when all were gone":   {knows(), sees(tidy), changedSkills(inPlace(far, tidies)), "tidy"},
		"never known and not available": {Known{}, sees(off, broken, user), "", ""},
	} {
		note, told := SkillsNote(c.k, c.seen, MaxSkillList)
		if note != c.note {
			t.Errorf("%s: got\n%s\nwant\n%s", name, note, c.note)
		}
		var names []string
		for skill, state := range told {
			if state == "" {
				skill = "-" + skill
			}
			names = append(names, skill)
		}
		slices.Sort(names)
		if got := strings.Join(names, " "); got != c.told {
			t.Errorf("%s: told is %q, not %q", name, got, c.told)
		}
		if c.k.Skills == nil {
			c.k.Skills = map[string]string{}
		}
		if (note == "") != (told == nil) {
			t.Errorf("%s: the log has %v", name, told)
		}
		c.k.hear(&log.Told{Skills: told})
		if again, _ := SkillsNote(c.k, c.seen, MaxSkillList); again != "" {
			t.Errorf("%s: told again is %s", name, again)
		}
	}
}

// What had no room is told once there is some, and only that.
func TestSkillsThatWait(t *testing.T) {
	const place = "/ida/.agents/skills"
	k := Known{Skills: map[string]string{}}
	seen := &SkillsSeen{Found: someSkills(place, 300, 250)}
	for i := range seen.Found {
		seen.Found[i].State = fmt.Sprint("s", i)
	}
	tell := func(limit int) string {
		t.Helper()
		note, told := SkillsNote(k, seen, limit)
		k.hear(&log.Told{Skills: told})
		if most := limit + limit/4 + len(skillsText) + 100; len(note) > most {
			t.Errorf("the note has %d bytes, with a limit of %d", len(note), limit)
		}
		return note
	}
	first := tell(3000)
	n := len(k.Skills)
	if want := fmt.Sprintf("%d more skills have no room here.", 300-n); n < 100 || n > 299 || !strings.Contains(first, want) {
		t.Errorf("with little room %d skills are told in %s", n, first)
	}
	if again := tell(3000); again != "" {
		t.Errorf("without more room it is told %s", again)
	}
	if second := tell(MaxSkillList); len(k.Skills) != 300 || strings.Count(second, "\n- ") != 300-n || strings.Contains(second, "no room") {
		t.Errorf("then %d are known, from %s", len(k.Skills), second)
	}
	if again := tell(MaxSkillList); again != "" {
		t.Errorf("then it is told %s", again)
	}

	// One that has no room any more can't be told as changed. So the model shall not go
	// on by what it knows of it, until there is room again.
	seen.Found[299].State = "edited"
	if got := tell(3000); got != goneSkills+"loaf-299\n</skills>" {
		t.Errorf("an edit without room is told as %s", got)
	}
	if again := tell(3000); again != "" {
		t.Errorf("then it is told %s", again)
	}
	if got := tell(MaxSkillList); !strings.Contains(got, newSkillsText) || strings.Count(got, "\n- ") != 1 || k.Skills["loaf-299"] != "edited" {
		t.Errorf("with room it is told %s", got)
	}

	// Of many that are gone some wait, and none for ever.
	seen.Found = nil
	for range 300 {
		if tell(300) == "" {
			break
		}
	}
	if len(k.Skills) != 0 {
		t.Errorf("%d are still known", len(k.Skills))
	}
	if got := thatFit([]string{"a-very-long-name", "b"}, 3); len(got) != 1 {
		t.Errorf("with no room it names %q", got)
	}
}
