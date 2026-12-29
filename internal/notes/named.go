package notes

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/afrase/deshi/internal/skills"
	"github.com/afrase/deshi/internal/view"
)

// MaxSkill is the most of a skill's text that a message with /name brings, in bytes.
const MaxSkill = 32 << 10

// NamedSkill is a skill that the user has named, with its text.
type NamedSkill struct {
	skills.Found

	word string // as they wrote it: its name, or that of its folder
}

// NamedIn gives the skill whose /name words begin with, nil if they name none, also
// if it is one that can't be used. Only a look that still has the texts can say it.
func (seen *SkillsSeen) NamedIn(words string) *NamedSkill {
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
		for i := range seen.Found {
			f := &seen.Found[i]
			if called(f) == word && f.HiddenBy == "" && (first == nil || first.Err != nil && f.Err == nil) {
				first = f
			}
		}
		switch {
		case first == nil:
		case first.OnlyModel: // so /name is nothing but words
			return nil
		default:
			return &NamedSkill{*first, word}
		}
	}
	return nil
}

// Note gives the model the skill as it is now, in about so many bytes at most.
func (n *NamedSkill) Note(limit int) string {
	first := []string{"The user requested /" + n.word + ". Follow this skill. Relative paths start in its folder."}
	first = append(first, n.Marks.Explained(n.word)...)
	text := strings.Trim(n.start(limit), "\r\n")
	return view.Note("skill", [][2]string{{"name", n.Name}, {"file", n.File}}, Joined("\n\n", strings.Join(first, " "), text))
}

// start gives the text, or the whole lines at its start that fit and where the rest
// is.
func (n *NamedSkill) start(limit int) string {
	if len(n.Text) <= limit {
		return n.Text
	}
	rest := func(bytes, line int) string {
		return fmt.Sprintf("[... %d bytes left out. Read the rest in %s from line %d on ...]", bytes, ForBash(n.File), line)
	}
	most := max(0, limit-len(rest(len(n.Text), n.Line+len(n.Text))))
	kept := n.Text[:strings.LastIndexByte(n.Text[:most], '\n')+1]
	return kept + rest(len(n.Text)-len(kept), n.Line+strings.Count(kept, "\n"))
}
