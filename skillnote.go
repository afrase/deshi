package deshi

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/afrase/deshi/internal/skills"
	"github.com/afrase/deshi/internal/view"
)

// mostNamed is how many of the skills that the user has named are named again after
// a compaction.
const mostNamed = 3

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
	found []skills.Found
	away  bool // something can't be read now, so what is missing may only be there
}

// lookForSkills sees which skills there are now, with their texts. It returns early,
// with nil, when ctx is done, since a disk may take its time.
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
		return &skillsSeen{found: found, away: err != nil}, nil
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
//
// One that has changed and has no room in the list is among them. Else the model would
// go on by the old text, or look for the file where it was.
func (seen *skillsSeen) gone(known map[string]string, list []skillLine) []string {
	there, read := map[string]bool{}, map[string]bool{}
	for _, l := range list {
		there[l.Name] = l.text != "" || l.State == known[l.Name]
	}
	for i := range seen.found {
		f := &seen.found[i]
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

// lastOf gives the last few of the skills with these names that /name still loads.
func (seen *skillsSeen) lastOf(names []string) []*skills.Found {
	var last []*skills.Found
	for _, name := range slices.Backward(names) {
		i := slices.IndexFunc(seen.found, func(f skills.Found) bool { return f.Name == name && f.ForUser() })
		if i >= 0 && len(last) < mostNamed {
			last = append(last, &seen.found[i])
		}
	}
	slices.Reverse(last)
	return last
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
	gone := thatFit(seen.gone(k.skills, list.lines), limit/4)
	news := slices.DeleteFunc(list.lines, func(l skillLine) bool { return l.text == "" || k.skills[l.Name] == l.State })
	for _, l := range news {
		told[l.Name] = l.State
		marks |= l.Marks
	}
	var named []string
	if k.forgot {
		for _, f := range seen.lastOf(k.named) {
			named = append(named, strconv.Quote(f.File))
			marks |= f.Marks
		}
	}

	var lines []string
	if len(news) > 0 {
		text := newSkillsText
		if !k.rules {
			text = skillsText
		}
		lines = append(lines, joined(" ", append([]string{text}, marks.Explained("")...)...), joined("\n", underPlaces(news), list.more))
	} else {
		lines = marks.Explained("")
	}
	if len(gone) > 0 {
		for _, name := range gone {
			told[name] = ""
		}
		lines = append(lines, "No longer available: "+strings.Join(gone, ", "))
	}
	if k.forgot && len(news)+len(named) > 0 {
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

// canWait says whether there is nothing to tell but skills that are gone. Those are
// what the last message had no room for. Without waiting for the next one, each request
// of the turn would have a few more of them, after the user's words.
func (n *news) canWait() bool {
	if len(n.notes) != 1 || len(n.told.Skills) == 0 {
		return false
	}
	for _, state := range n.told.Skills {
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
