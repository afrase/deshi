package deshi

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/skills"
	"github.com/afrase/deshi/internal/view"
)

// maxSkill is the most of a skill's text that a message with /name brings, in bytes.
const maxSkill = 32 << 10

// namedSkill is a skill that the user has named, with its text.
type namedSkill struct {
	skills.Found

	word string // as they wrote it: its name, or that of its folder
}

// namedIn gives the skill whose /name words begin with, nil if they name none, also
// if it is one that can't be used. Only a look that still has the texts can say it.
func (seen *skillsSeen) namedIn(words string) *namedSkill {
	word, ok := strings.CutPrefix(strings.TrimSpace(words), "/")
	if !ok || seen == nil {
		return nil
	}
	if end := strings.IndexFunc(word, unicode.IsSpace); end >= 0 {
		word = word[:end]
	}
	for _, called := range []func(*skills.Found) string{
		func(f *skills.Found) string { return f.Name },
		func(f *skills.Found) string { return filepath.Base(filepath.Dir(f.File)) },
	} {
		var first *skills.Found // that is called so, or the one that can be used
		for i := range seen.found {
			f := &seen.found[i]
			if called(f) == word && f.HiddenBy == "" && (first == nil || first.Err != nil && f.Err == nil) {
				first = f
			}
		}
		switch {
		case first == nil:
		case first.OnlyModel: // so /name is nothing but words
			return nil
		default:
			return &namedSkill{*first, word}
		}
	}
	return nil
}

// refused says why the message can't have the skill, nil if it can or names none.
// Else the model would get a word that it knows nothing of.
func (n *namedSkill) refused() error {
	if n == nil || n.ForUser() {
		return nil
	}
	return &SkillError{Name: n.Name, File: n.File, Off: n.Off, Err: n.Err}
}

// note gives the model the skill as it is now, in about so many bytes at most.
func (n *namedSkill) note(limit int) string {
	first := []string{"The user named this skill with /" + n.word + ". Follow it for their message."}
	if len(n.Text) <= limit { // else the note on all skills has it read the file once more
		first = append(first, "Here is all of its text, so you need not read the file.")
	}
	first = append(first, "Relative paths in it start at the file's folder.")
	first = append(first, n.Marks.Explained(n.word)...)
	text := strings.Trim(n.start(limit), "\r\n")
	return view.Note("skill", [][2]string{{"name", n.Name}, {"file", n.File}}, joined("\n\n", strings.Join(first, " "), text))
}

// start gives the text, or the whole lines at its start that fit and where the rest
// is.
func (n *namedSkill) start(limit int) string {
	if len(n.Text) <= limit {
		return n.Text
	}
	rest := func(bytes, line int) string {
		return fmt.Sprintf("[... %d bytes left out. Read the rest in %s from line %d on ...]", bytes, forBash(n.File), line)
	}
	most := max(0, limit-len(rest(len(n.Text), n.Line+len(n.Text))))
	kept := n.Text[:strings.LastIndexByte(n.Text[:most], '\n')+1]
	return kept + rest(len(n.Text)-len(kept), n.Line+strings.Count(kept, "\n"))
}

// input puts a message in the log's form, with the text of the skill that it names
// as the last of its notes.
func (s *Session) input(p Prompt, named *namedSkill) (log.Input, error) {
	in, err := p.input(s.dir)
	if err != nil || named == nil {
		return in, err
	}
	picked, _ := lastOptions(s.records)
	in.Skill = &log.Skill{Name: named.Name, File: named.File}
	in.Notes = append(in.Notes, named.note(min(maxSkill, share(picked.Window)/2)))
	return in, nil
}
