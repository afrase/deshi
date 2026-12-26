package deshi

import (
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/afrase/deshi/internal/skills"
)

const (
	maxSkillList = 16 << 10 // the most that the list of skills takes, in bytes
	leastAbout   = 40       // a description isn't cut to fewer characters; it goes before that
)

// How much of a skill the list has, as in Skill.Told.
const (
	toldWhole = "whole"
	toldShort = "short"
	toldName  = "name"
)

// skillList is what the model may be told of the skills that are there.
type skillList struct {
	lines []skillLine // of all that belong in it, those of the places that win first
	more  string      // says how many have no room; "" if all have
}

// skillLine is a skill and its line in the list, "" if it has no room.
type skillLine struct {
	skills.Found

	text string
}

// skillShelf is the part of a list that has the skills of one place.
type skillShelf struct {
	lines []skillLine
	about int // the most characters of a description; 0 is only names
	kept  int // so many lines have room, from the first on
	size  int // of those with their heading, in bytes
}

// fitSkills makes the list of the skills that the model is told of, as they come from
// a skills.Store, in at most limit bytes. The nearest place is cut last. So each step
// goes from the last place to the first, and only as far as it has to: descriptions
// are cut to one length for a place, then a place has only names, and then names are
// left out from its end.
func fitSkills(found []skills.Found, limit int) skillList {
	var lines []skillLine
	for _, f := range found {
		if f.ForModel() {
			lines = append(lines, skillLine{Found: f})
		}
	}
	var shelves []*skillShelf
	for rest := lines; len(rest) > 0; {
		n := slices.IndexFunc(rest, func(l skillLine) bool { return l.Place.Folder != rest[0].Place.Folder })
		if n < 0 {
			n = len(rest)
		}
		shelf := &skillShelf{lines: rest[:n], kept: n}
		shelf.cut(skills.MaxDescription)
		shelves, rest = append(shelves, shelf), rest[n:]
	}

	size := func() int {
		n := len(noRoom(shelves, limit))
		for _, s := range shelves {
			n += s.size
		}
		return n
	}
	asLongAsFits := func(s *skillShelf) {
		left := limit - size() + s.size
		s.cut(leastAbout + sort.Search(skills.MaxDescription-leastAbout, func(i int) bool {
			s.cut(leastAbout + i + 1)
			return s.size > left
		}))
	}
	for _, step := range []func(*skillShelf){
		asLongAsFits,
		func(s *skillShelf) { s.cut(0) },
		func(s *skillShelf) {
			for s.kept > 0 && size() > limit {
				s.leaveOut()
			}
		},
	} {
		for _, s := range slices.Backward(shelves) {
			if size() <= limit {
				break
			}
			step(s)
		}
	}
	// A whole place that went down to names may have made more room than was needed.
	for _, s := range shelves {
		if s.about > 0 {
			asLongAsFits(s)
		}
	}
	for _, s := range shelves {
		s.write()
	}
	return skillList{lines: lines, more: noRoom(shelves, limit)}
}

// cut gives each description at most so many characters.
func (s *skillShelf) cut(about int) {
	s.about = about
	s.size = len(s.heading()) + 1
	for i := range s.kept {
		s.size += len(s.line(i)) + 1
	}
}

// leaveOut leaves out the last line, and the heading with the only one.
func (s *skillShelf) leaveOut() {
	s.kept--
	s.size -= len(s.line(s.kept)) + 1
	if s.kept == 0 {
		s.size = 0
	}
}

func (s *skillShelf) heading() string { return skillHeading(s.lines[0].Place.Folder) }

func skillHeading(folder string) string {
	return "In " + forBash(folder) + ", each in NAME/SKILL.md:"
}

// forBash gives a path as the model can put it in a command for bash, so that it
// names that file and nothing in it is run. Line breaks and the like are escaped, so
// no folder's name gets a line of its own.
func forBash(path string) string {
	if !strings.ContainsFunc(path, unicode.IsControl) {
		return `"` + inQuotes.Replace(path) + `"`
	}
	var b strings.Builder
	b.WriteString("$'")
	for _, r := range path {
		switch {
		case unicode.IsControl(r):
			for _, c := range []byte(string(r)) {
				fmt.Fprintf(&b, `\x%02x`, c)
			}
		case r == '\\' || r == '\'':
			b.WriteByte('\\')
			fallthrough
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('\'')
	return b.String()
}

var inQuotes = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", `\$`, "`", "\\`")

// line names the folder of a skill only if that has another name, or one that bash
// wouldn't take as it stands.
func (s *skillShelf) line(i int) string {
	skill := &s.lines[i]
	line := "- " + skill.Name
	if folder := filepath.Base(filepath.Dir(skill.File)); forBash(folder) != `"`+skill.Name+`"` {
		line += " (in " + forBash(folder) + ")"
	}
	if s.about > 0 && skill.Description != "" {
		line += ": " + skills.Shorten(skill.Description, s.about)
	}
	return line
}

func (s *skillShelf) write() {
	for i := range s.kept {
		skill := &s.lines[i]
		skill.text = s.line(i)
		switch about := skills.Shorten(skill.Description, s.about); {
		case about == skill.Description: // also if it has none
			skill.Told = toldWhole
		case s.about > 0:
			skill.Told = toldShort
		default:
			skill.Told = toldName
		}
	}
}

// noRoom says how many skills are left out and where they are. A list with little
// room doesn't fill it with folders.
func noRoom(shelves []*skillShelf, limit int) string {
	left := 0
	folders := ""
	for _, s := range shelves {
		if s.kept == len(s.lines) {
			continue
		}
		left += len(s.lines) - s.kept
		if next := ", " + forBash(s.lines[0].Place.Folder); len(folders)+len(next) <= limit/4 {
			folders += next
		}
	}
	text := fmt.Sprintf("%d more skills have no room here.", left)
	if left == 1 {
		text = "1 more skill has no room here."
	}
	if folders != "" {
		text += " Look in: " + strings.TrimPrefix(folders, ", ")
	}
	if left == 0 || len(text) > limit {
		return ""
	}
	return text
}

// underPlaces writes the lines that have a text, each under its place.
func underPlaces(lines []skillLine) string {
	var all []string
	folder := ""
	for _, l := range lines {
		if l.text == "" {
			continue
		}
		if l.Place.Folder != folder {
			folder = l.Place.Folder
			all = append(all, skillHeading(folder))
		}
		all = append(all, l.text)
	}
	return strings.Join(all, "\n")
}
