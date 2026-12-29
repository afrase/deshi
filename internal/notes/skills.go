package notes

import (
	"slices"
	"strings"

	"github.com/afrase/deshi/internal/skills"
	"github.com/afrase/deshi/internal/view"
)

// mostNamed is how many of the skills that the user has named are named again after
// a compaction.
const mostNamed = 3

const (
	skillsText    = "Skills are reusable instructions. Read a SKILL.md with bash when useful. Relative paths start in its folder."
	newSkillsText = "New or changed skills."
	forgotText    = "Earlier skill text was compacted."
)

// SkillsSeen is what a look at the skills has found.
type SkillsSeen struct {
	Found []skills.Found
	Away  bool // something can't be read now, so what is missing may only be there
}

// WithoutTexts lets go of what the files say, which nobody needs any more. A quiet
// chat keeps only what the list is made of.
func (seen *SkillsSeen) WithoutTexts() {
	for i := range seen.Found {
		f := &seen.Found[i]
		f.Name, f.Description = strings.Clone(f.Name), strings.Clone(f.Description) // they may be parts of the text
		f.Text, f.Hint = "", ""
	}
}

// gone gives those of the known skills that the model can't use any more, sorted. Of
// one that isn't there nobody knows that while something can't be read.
//
// One that has changed and has no room in the list is among them. Else the model would
// go on by the old text, or look for the file where it was.
func (seen *SkillsSeen) gone(known map[string]string, list []SkillLine) []string {
	there, read := map[string]bool{}, map[string]bool{}
	for _, l := range list {
		there[l.Name] = l.Label != "" || l.State == known[l.Name]
	}
	for i := range seen.Found {
		f := &seen.Found[i]
		read[f.Name] = read[f.Name] || f.Off || !f.Away
	}
	var gone []string
	for name := range known {
		if !there[name] && (read[name] || !seen.Away) {
			gone = append(gone, name)
		}
	}
	slices.Sort(gone)
	return gone
}

// lastOf gives the last few of the skills with these names that /name still loads.
func (seen *SkillsSeen) lastOf(names []string) []*skills.Found {
	var last []*skills.Found
	for _, name := range slices.Backward(names) {
		i := slices.IndexFunc(seen.Found, func(f skills.Found) bool { return f.Name == name && f.ForUser() })
		if i >= 0 && len(last) < mostNamed {
			last = append(last, &seen.Found[i])
		}
	}
	slices.Reverse(last)
	return last
}

// SkillsNote tells of the skills that are not as the model knows them, and gives the
// same for the log. Their list takes at most limit bytes, and a quarter of that the
// names of those that are gone. What has no room isn't in the log, so it comes later.
//
// Without a look nobody knows anything, so nothing can be said.
func SkillsNote(k Known, seen *SkillsSeen, limit int) (string, map[string]string) {
	return SkillDisclosure(k, seen, limit, nil)
}

// SkillDisclosure also records the detail shown for each skill in display.
func SkillDisclosure(k Known, seen *SkillsSeen, limit int, display map[string]string) (note string, told map[string]string) {
	if seen == nil {
		return "", nil
	}
	told = map[string]string{}
	var marks skills.Marks
	list := FitSkills(seen.Found, limit)
	gone := thatFit(seen.gone(k.Skills, list.Lines), limit/4)
	news := slices.DeleteFunc(list.Lines, func(l SkillLine) bool { return l.Label == "" || k.Skills[l.Name] == l.State })
	for _, l := range news {
		told[l.Name] = l.State
		if display != nil {
			display[l.Name] = l.Told
		}
		marks |= l.Marks
	}
	var named []string
	if k.Forgot {
		for _, f := range seen.lastOf(k.Named) {
			named = append(named, ForBash(f.File))
			marks |= f.Marks
		}
	}

	var lines []string
	if len(news) > 0 {
		text := newSkillsText
		if !k.Rules {
			text = skillsText
		}
		lines = append(lines, Joined(" ", append([]string{text}, marks.Explained("")...)...), Joined("\n", underPlaces(news), list.more))
	} else {
		lines = marks.Explained("")
	}
	if len(gone) > 0 {
		for _, name := range gone {
			told[name] = ""
		}
		lines = append(lines, "No longer available: "+strings.Join(gone, ", "))
	}
	if k.Forgot && len(news)+len(named) > 0 {
		lines = append(lines, forgotText)
	}
	if len(named) > 0 { // one that is only for the user is in no list
		lines = append(lines, "The user had named with /name: "+strings.Join(named, ", "))
	}
	if len(lines) == 0 {
		return "", nil
	}
	return view.Note("skills", nil, strings.Join(lines, "\n")), told
}

// CanWait says whether there is nothing to tell but skills that are gone. Those are
// what the last message had no room for. Without waiting for the next one, each request
// of the turn would have a few more of them, after the user's words.
func (n *News) CanWait() bool {
	if len(n.Notes) != 1 || len(n.Told.Skills) == 0 {
		return false
	}
	for _, state := range n.Told.Skills {
		if state != "" {
			return false
		}
	}
	return true
}

// thatFit gives the first names that fit in about so many bytes, and always one, so
// that none waits for ever.
func thatFit(names []string, limit int) []string {
	for i, name := range names {
		if limit -= len(name) + len(", "); limit < 0 {
			return names[:max(i, 1)]
		}
	}
	return names
}

// Joined leaves out what is empty.
func Joined(between string, texts ...string) string {
	return strings.Join(slices.DeleteFunc(texts, func(s string) bool { return s == "" }), between)
}
