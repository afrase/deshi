package deshi

import (
	"github.com/afrase/deshi/internal/engine"
	"github.com/afrase/deshi/internal/skills"
)

type (
	// Skill is a folder with instructions for a certain task, in the format of
	// agentskills.io. File is its SKILL.md, and Place where it was found.
	//
	// Name is that of its front matter, or of its folder if that one can't be used.
	// Description is one line of at most 1,024 characters, with when to use the skill,
	// and Hint says what may follow its name. All three are the author's words.
	//
	// Off, HiddenBy (the file of the skill with the same name that comes first) and Err
	// say why chats don't have it. The model isn't told of one that is OnlyUser, and
	// /name doesn't load one that is OnlyModel. ForUser and ForModel say what comes of
	// all that.
	//
	// Told is how the list of a chat with a large window has it: "whole", "short" with
	// a part of its description, "name" without one, or "" for not at all.
	Skill = skills.Skill
	// SkillPlace is a folder with skills: a Project's, or else the user's own. A Shared
	// one is .agents/skills, which many agents read. Err says why it can't be read, and
	// is nil also if it isn't there. One that a worktree lacks has an error too while the
	// main checkout, which may have it, can't be reached.
	SkillPlace = skills.Place
)

// SkillError is why a message that names a skill with /name wasn't taken.
type SkillError = engine.SkillError

// SkillPlaces gives where skills are looked for in a chat in folder, those that win
// first: .agents/skills in folder and in each one above it up to
// the top of its repository, then those in the user's home folder. In a worktree
// whose top lacks it, the main checkout supplies it. ""
// is for the user's own alone. They are there too beside an error, which is about
// folder.
func (h *Harness) SkillPlaces(folder string) ([]SkillPlace, error) {
	return h.core.SkillPlaces(folder)
}

// Skills gives all skills there, sorted by name, also those that can't be used. Of
// two with one name the first is the one that counts. The files are read each time.
//
// If the file with the user's switches can't be read they are there beside the
// error, and none can be used.
func (h *Harness) Skills(folder string) ([]Skill, error) {
	return h.core.Skills(folder)
}

// TurnSkill turns every skill of that name on or off for this user, in all folders.
// That is kept in skills.json in Config.Home, and no skill's file is changed. Open
// chats have it from their next message on.
func (h *Harness) TurnSkill(name string, on bool) error {
	return h.core.TurnSkill(name, on)
}
