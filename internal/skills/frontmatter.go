package skills

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The fields that are read of a skill's front matter. All others do nothing here.
const (
	fieldName      = "name"
	fieldAbout     = "description"
	fieldWhen      = "when_to_use"
	fieldHint      = "argument-hint"
	fieldOnlyUser  = "disable-model-invocation"
	fieldUserMayDo = "user-invocable"
)

// MaxDescription is how many characters a description has at most.
const MaxDescription = 1024

const fence = "---"

// about is what a SKILL.md says of its skill.
type about struct {
	name        string // "" if it has none that can be used
	description string
	hint        string
	onlyUser    bool
	onlyModel   bool
	text        string // without the front matter
	line        int    // of the file, where text begins
}

// parse reads a SKILL.md. The front matter is YAML, of which only the forms are
// known in which people write a word or a sentence. That takes no library, and the
// most common mistake, a colon in a value without quotes, does no harm.
//
// Beside an error there is what could be read.
func parse(file string) (about, error) {
	front, text, line, err := split(file)
	a := about{text: text, line: line}
	if err != nil {
		return a, err
	}
	fields := fieldsOf(front)
	a.name, _ = fields[fieldName].value()
	if a.name = strings.TrimSpace(a.name); !usable(a.name) {
		a.name = ""
	}
	a.description = described(fields, text)
	hint, ok := fields[fieldHint].value()
	if !ok { // [page] [shelf] is common there, and no valid YAML
		hint = plain(fields[fieldHint].first)
	}
	a.hint = oneLine(hint)
	// A guess could show the model what the author has hidden.
	var bad [2]error
	a.onlyUser, bad[0] = fields.isTrue(fieldOnlyUser, false)
	mayDo, err := fields.isTrue(fieldUserMayDo, true)
	a.onlyModel, bad[1] = !mayDo, err
	return a, errors.Join(bad[:]...)
}

// split takes the front matter from the text. A file without one is all text.
func split(file string) (front []string, text string, line int, err error) {
	first, rest, _ := strings.Cut(file, "\n")
	if !isFence(first) {
		return nil, file, 1, nil
	}
	for line = 2; rest != ""; line++ {
		var next string
		next, rest, _ = strings.Cut(rest, "\n")
		if isFence(next) {
			return front, rest, line + 1, nil
		}
		front = append(front, strings.TrimSuffix(next, "\r"))
	}
	return nil, file, 1, errors.New("its front matter has no closing " + fence)
}

func isFence(line string) bool { return strings.TrimRight(line, " \t\r") == fence }

// described gives the description in one line, with when to use the skill. Without
// one it begins with the first words of the text.
func described(fields fields, text string) string {
	description, _ := fields[fieldAbout].value()
	if description = oneLine(description); description == "" {
		for line := range strings.Lines(text) {
			if description = oneLine(strings.TrimLeft(line, "#- \t")); description != "" {
				break
			}
		}
	}
	when, _ := fields[fieldWhen].value()
	return Shorten(strings.TrimSpace(description+" "+oneLine(when)), MaxDescription)
}

// Shorten gives at most so many characters of a text, with "..." in place of what is
// missing.
func Shorten(text string, most int) string {
	const more = "..."
	if len(text) <= most || utf8.RuneCountInString(text) <= most {
		return text
	}
	left := max(0, most-len(more))
	for i := range text {
		if left == 0 {
			return text[:i] + more
		}
		left--
	}
	return text
}

// oneLine is text without line breaks and without what a terminal would obey.
func oneLine(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.Join(strings.Fields(text), " "))
}

// usable says whether a skill can have this name: it stands behind a slash, and the
// user's words follow it.
func usable(name string) bool {
	const most = 64
	return name != "" && utf8.ValidString(name) && utf8.RuneCountInString(name) <= most &&
		!strings.ContainsFunc(name, func(r rune) bool { return r == '/' || unicode.IsSpace(r) || unicode.IsControl(r) })
}

// field is one of the front matter as it is written.
type field struct {
	first string   // what stands behind its name
	more  []string // the lines that belong to it
}

type fields map[string]field

var fieldForm = regexp.MustCompile(`^["']?([A-Za-z0-9_-]+)["']?[ \t]*:(?:[ \t]+(.*))?$`)

var switchForm = regexp.MustCompile(`(` + fieldOnlyUser + `|` + fieldUserMayDo + `)["']?[ \t]*:`)

// fieldsOf finds the fields that begin at the start of a line. Of two with one name
// the last counts. A switch that stands anywhere else, but not in a field, is there
// without a value, so that nobody takes it for one that isn't set.
func fieldsOf(front []string) fields {
	all := fields{}
	name := "" // of the field that goes on; "" is one that nobody can read
	for _, line := range front {
		if line != "" && !strings.ContainsAny(line[:1], " \t") {
			name = ""
			if m := fieldForm.FindStringSubmatch(line); m != nil {
				name = m[1]
				all[name] = field{first: m[2]}
			}
		} else if name != "" {
			f := all[name]
			f.more = append(f.more, line)
			all[name] = f
		}
		if name == "" {
			for _, m := range switchForm.FindAllStringSubmatch(plain(line), -1) {
				all[m[1]] = field{}
			}
		}
	}
	return all
}

// isTrue reads a switch, which is as given if nobody has set it.
func (f fields) isTrue(name string, given bool) (bool, error) {
	set, ok := f[name]
	if !ok {
		return given, nil
	}
	text, _ := set.value()
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return given, fmt.Errorf("%s in its front matter has to be true or false, on a line that begins with it", name)
	}
}

// blockForm is what stands in front of a value on lines of its own.
var blockForm = regexp.MustCompile(`^[|>](?:[+-]?[1-9]?|[1-9][+-])(?:[ \t]+#.*)?$`)

// otherForm is what is no text: a list, a mapping, or what has or names an anchor or a
// type. Only a bracket that closes at the end makes a list. In "[Beta] Checks a page"
// somebody has forgotten the quotes.
var otherForm = regexp.MustCompile(`^(?:\[[^\]]*\]|\{[^}]*\}|\*\S*|(?:-\s|[&!])[\s\S]*|-)$`)

// value gives the text of a field, "" for none. It keeps the line breaks as they
// are written, since nobody needs more than one line of it. ok is false for what is
// no text, as a list.
func (f field) value() (text string, ok bool) {
	first, more := strings.TrimSpace(f.first), f.more
	for first == "" || first[0] == '#' { // it may begin further down
		if len(more) == 0 {
			return "", true
		}
		first, more = strings.TrimSpace(more[0]), more[1:]
	}
	if blockForm.MatchString(first) {
		return strings.Join(more, "\n"), true
	}
	if first[0] == '"' || first[0] == '\'' {
		if text, ok := unquoted(strings.Join(append([]string{first}, more...), "\n")); ok {
			return text, true
		}
		// The quotes are part of what somebody meant to say.
	}
	lines := []string{plain(first)}
	for _, line := range more {
		lines = append(lines, plain(line))
	}
	if text = strings.TrimSpace(strings.Join(lines, "\n")); otherForm.MatchString(text) {
		return "", false
	}
	return text, true
}

var commentForm = regexp.MustCompile(`(?:^|[ \t])#.*$`)

// plain is a line of a value without quotes, without the comment after it.
func plain(line string) string {
	return strings.TrimSpace(commentForm.ReplaceAllString(line, ""))
}

// unquoted reads a text that begins with a quote. It says no if the text doesn't
// end where that one does.
func unquoted(text string) (string, bool) {
	var out strings.Builder
	quote, rest := text[0], text[1:]
	for rest != "" {
		c := rest[0]
		rest = rest[1:]
		switch {
		case c == '\'' && quote == c && strings.HasPrefix(rest, "'"):
			out.WriteByte(c)
			rest = rest[1:]
		case c == quote:
			for line := range strings.Lines(rest) {
				if plain(strings.TrimSuffix(line, "\n")) != "" {
					return "", false
				}
			}
			return out.String(), true
		case c == '\\' && quote == '"':
			r, after, ok := escaped(rest)
			if !ok {
				return "", false
			}
			out.WriteString(r)
			rest = after
		default:
			out.WriteByte(c)
		}
	}
	return "", false
}

// escapes are the characters that a letter behind a backslash stands for. The other
// letters that YAML knows are for characters that no line has room for.
var escapes = map[byte]string{
	'"': `"`, '\\': `\`, '/': "/", ' ': " ", 't': "\t", '\t': "\t", 'n': "\n", 'r': "\n", 'N': "\n", 'L': "\n", 'P': "\n", '_': " ",
	'0': "", 'a': "", 'b': "", 'e': "", 'f': "", 'v': "",
}

// escaped reads what stands behind a backslash.
func escaped(rest string) (text, after string, ok bool) {
	if rest == "" {
		return "", "", false
	}
	c, rest := rest[0], rest[1:]
	if c == '\n' { // the line goes on
		return "", strings.TrimLeft(rest, " \t"), true
	}
	if text, ok = escapes[c]; ok {
		return text, rest, true
	}
	digits := map[byte]int{'x': 2, 'u': 4, 'U': 8}[c]
	if digits == 0 || len(rest) < digits {
		return "", "", false
	}
	n, err := strconv.ParseUint(rest[:digits], 16, 32)
	if err != nil || n > unicode.MaxRune {
		return "", "", false
	}
	return string(rune(n)), rest[digits:], true
}
