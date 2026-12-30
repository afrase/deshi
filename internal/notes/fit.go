package notes

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/afrase/deshi/internal/skills"
)

// MaxSkillList is the most that the list of skills takes, in bytes.
const MaxSkillList = 16 << 10

// SkillList is what the model may be told of the skills that are there.
type SkillList struct {
	Lines []SkillLine // of all that belong in it, those of the places that win first
	more  string      // says how many have no room; "" if all have
}

// SkillLine is a skill and its line in the list, "" if it has no room.
type SkillLine struct {
	skills.Found

	Label string
}

// FitSkills groups the names by folder, nearest first. Leave out the last
// names until the list and the note about missing skills fit together.
func FitSkills(found []skills.Found, limit int) SkillList {
	var lines []SkillLine
	for _, f := range found {
		if f.ForModel() {
			lines = append(lines, SkillLine{Found: f})
		}
	}
	// Each heading counts with the first skill under it.
	size := func(i int) int {
		n := len(lines[i].Label) + 1
		if folder := lines[i].Place.Folder; i == 0 || folder != lines[i-1].Place.Folder {
			n += len(skillHeading(folder)) + 1
		}
		return n
	}
	used, kept := 0, 0
	for i := range lines {
		l := &lines[i]
		l.Label, l.Told = skillLabel(l), "name"
		used += size(i)
		kept++
		if used > limit {
			break
		}
	}
	more := ""
	for kept > 0 && used+len(more) > limit {
		kept--
		used -= size(kept)
		lines[kept].Label, lines[kept].Told = "", ""
		more = noRoom(lines[kept:], limit)
	}
	return SkillList{Lines: lines, more: more}
}

func skillHeading(folder string) string {
	return ForBash(folder) + "/NAME/SKILL.md:"
}

// ForBash gives a path as the model can put it in a command for bash, so that it
// names that file and nothing in it is run. Line breaks and the like are escaped, so
// no folder's name gets a line of its own.
func ForBash(path string) string {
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

// skillLabel names the folder of a skill only if that has another name, or one that bash
// wouldn't take as it stands.
func skillLabel(skill *SkillLine) string {
	line := "- " + skill.Name
	if folder := filepath.Base(filepath.Dir(skill.File)); ForBash(folder) != `"`+skill.Name+`"` {
		line += " (in " + ForBash(folder) + ")"
	}
	return line
}

// noRoom says how many skills are left out and where they are. A list with little
// room doesn't fill it with folders.
func noRoom(omitted []SkillLine, limit int) string {
	folders := ""
	for i, line := range omitted {
		if i > 0 && line.Place.Folder == omitted[i-1].Place.Folder {
			continue
		}
		if next := ", " + ForBash(line.Place.Folder); len(folders)+len(next) <= limit/4 {
			folders += next
		}
	}
	left := len(omitted)
	text := fmt.Sprintf("%d more skills have no room here.", left)
	if left == 1 {
		text = "1 more skill has no room here."
	}
	if folders != "" {
		text += " Look in: " + strings.TrimPrefix(folders, ", ")
	}
	if len(text) > limit {
		return ""
	}
	return text
}

// underPlaces writes the lines that have a text, each under its place.
func underPlaces(lines []SkillLine) string {
	var all []string
	folder := ""
	for _, l := range lines {
		if l.Label == "" {
			continue
		}
		if l.Place.Folder != folder {
			folder = l.Place.Folder
			all = append(all, skillHeading(folder))
		}
		all = append(all, l.Label)
	}
	return strings.Join(all, "\n")
}
