package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/notes"
	"github.com/afrase/deshi/internal/skills"
	"github.com/afrase/deshi/internal/view"
)

type (
	// Skill is a skill from the user's or project's files.
	Skill = skills.Skill
	// SkillPlace is a folder searched for skills.
	SkillPlace = skills.Place
)

// SkillPlaces gives the folders in search order.
func (h *Harness) SkillPlaces(folder string) ([]SkillPlace, error) {
	return h.skills.Places(folder)
}

// Skills reads the files and marks what fits in the largest list of skills.
func (h *Harness) Skills(folder string) ([]Skill, error) {
	found, _, err := h.skills.List(folder)
	told := map[string]string{}
	for _, line := range notes.FitSkills(found, notes.MaxSkillList).Lines {
		told[line.File] = line.Told
	}
	all := make([]Skill, len(found))
	for i, f := range found {
		all[i] = f.Skill
		all[i].Told = told[f.File]
	}
	slices.SortStableFunc(all, func(a, b Skill) int { return cmp.Compare(a.Name, b.Name) })
	return all, err
}

// TurnSkill turns every skill of that name on or off for this user, in all folders.
// That is kept in skills.json in Config.Home, and no skill's file is changed. Open
// chats have it from their next message on.
func (h *Harness) TurnSkill(name string, on bool) error {
	return h.skills.Turn(name, on)
}

// SkillError is why a message that names a skill with /name wasn't taken.
type SkillError struct {
	Name, File string
	Off        bool  // the user has turned it off; else Err says what is wrong
	Err        error // why it can't be used
}

func (e *SkillError) Error() string {
	if e.Off {
		return "the skill " + e.Name + " is turned off"
	}
	return "the skill " + e.Name + " can't be used: " + e.Err.Error()
}

func (e *SkillError) Unwrap() error { return e.Err }

// lookForSkills sees which skills there are now, with their texts. It returns early,
// with nil, when ctx is done, since a disk may take its time.
func (s *Session) lookForSkills(ctx context.Context) *notes.SkillsSeen {
	seen, _ := away(ctx, s, func() (*notes.SkillsSeen, error) { // a panic is in the harness's log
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
		return &notes.SkillsSeen{Found: found, Away: err != nil}, nil
	})
	return seen
}

// refusedSkill says why the message can't have the skill, nil if it can or names none.
// Else the model would get a word that it knows nothing of.
func refusedSkill(n *notes.NamedSkill) error {
	if n == nil || n.ForUser() {
		return nil
	}
	return &SkillError{Name: n.Name, File: n.File, Off: n.Off, Err: n.Err}
}

// input puts a message in the log's form, with the text of the skill that it names
// as the last of its notes.
func (s *Session) input(p Prompt, named *notes.NamedSkill) (log.Input, error) {
	in, err := p.input(s.dir)
	if err != nil || named == nil {
		return in, err
	}
	_, picked, _ := view.Picked(s.records)
	in.Skill = &log.Skill{Name: named.Name, File: named.File}
	in.Notes = append(in.Notes, named.Note(min(notes.MaxSkill, share(picked.Window)/2)))
	return in, nil
}
