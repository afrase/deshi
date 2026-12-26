package deshi

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/afrase/deshi/internal/skills"
	"github.com/afrase/deshi/internal/view"
)

const (
	skillsText = "Skills are instructions for certain tasks, each in a file, kept by the user or the project. " +
		"If the user names one, or if a step of your work is what a description speaks of, " +
		"you must read that skill's whole file with bash before you do the step, and then follow it. " +
		"This also holds for a step that comes up in the middle of your work. If the output is cut, read the rest too. " +
		"Relative paths in a skill start at its file's folder. Later notes like this one name only what has changed."
	newSkillsText = "New or changed skills. Read the file of one again before you use it, even if you have read it before."
	forgotText    = "This chat was cut down. What you read of a skill before is no longer in it. " +
		"If you are still working by one, read its file again before you go on."
)

// skillsSeen is what a look at the skills has found.
type skillsSeen struct {
	found []skills.Found // without their texts
	away  bool           // something can't be read now, so what is missing may only be there
}

// lookForSkills sees which skills there are now. It returns early, with nil, when ctx
// is done, since a disk may take its time.
func (s *Session) lookForSkills(ctx context.Context) *skillsSeen {
	seen, _ := away(ctx, s, func() (*skillsSeen, error) { // a panic is in the harness's log
		found, places, err := s.h.skills.List(s.first.Folder)
		wrong := []error{err}
		for _, p := range places {
			if p.Err != nil {
				wrong = append(wrong, fmt.Errorf("%s: %w", p.Folder, p.Err))
			}
		}
		for i := range found {
			if f := &found[i]; f.Away && err == nil { // else all of them may say the same
				wrong = append(wrong, fmt.Errorf("%s: %w", f.File, f.Err))
			}
		}
		err = errors.Join(wrong...)
		if err != nil {
			s.h.config.Log.Warn("not all skills could be read", "chat", s.id, "error", err)
		}
		seen := &skillsSeen{found: found, away: err != nil}
		seen.withoutTexts()
		return seen, nil
	})
	return seen
}

// withoutTexts lets go of what the files say, which nobody needs any more. A quiet
// chat keeps only what the list is made of.
func (seen *skillsSeen) withoutTexts() {
	for i := range seen.found {
		f := &seen.found[i]
		f.Name, f.Description = strings.Clone(f.Name), strings.Clone(f.Description) // they may be parts of the text
		f.Text, f.Hint = "", ""
	}
}

// gone gives those of the known skills that the model can't use any more, sorted. Of
// one that isn't there nobody knows that while something can't be read.
func (seen *skillsSeen) gone(known map[string]string) []string {
	there, read := map[string]bool{}, map[string]bool{}
	for i := range seen.found {
		f := &seen.found[i]
		there[f.Name] = there[f.Name] || f.ForModel()
		read[f.Name] = read[f.Name] || f.Off || !f.Away
	}
	var gone []string
	for name := range known {
		if !there[name] && (read[name] || !seen.away) {
			gone = append(gone, name)
		}
	}
	slices.Sort(gone)
	return gone
}

// skillsNote tells of the skills that are not as the model knows them, and gives the
// same for the log. Their list takes at most limit bytes, and a quarter of that the
// names of those that are gone. What has no room isn't in the log, so it comes later.
//
// Without a look nobody knows anything, so nothing can be said.
func skillsNote(k known, seen *skillsSeen, limit int) (note string, told map[string]string) {
	if seen == nil {
		return "", nil
	}
	told = map[string]string{}
	var marks skills.Marks
	list := fitSkills(seen.found, limit)
	news := slices.DeleteFunc(list.lines, func(l skillLine) bool { return l.text == "" || k.skills[l.Name] == l.State })
	for _, l := range news {
		told[l.Name] = l.State
		marks |= l.Marks
	}

	var lines []string
	if len(news) > 0 {
		text := newSkillsText
		if !k.rules {
			text = skillsText
		}
		lines = append(lines, joined(" ", append([]string{text}, marks.Explained("")...)...), joined("\n", underPlaces(news), list.more))
	}
	if gone := thatFit(seen.gone(k.skills), limit/4); len(gone) > 0 {
		for _, name := range gone {
			told[name] = ""
		}
		lines = append(lines, "No longer available: "+strings.Join(gone, ", "))
	}
	if k.forgot && len(news) > 0 {
		lines = append(lines, forgotText)
	}
	if len(lines) == 0 {
		return "", nil
	}
	return view.Note("skills", nil, strings.Join(lines, "\n")), told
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
