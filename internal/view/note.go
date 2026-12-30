package view

import (
	"regexp"
	"strings"

	"github.com/afrase/deshi/internal/log"
)

var (
	closingNote = regexp.MustCompile(`(?i)<(\s*/\s*note)`)
	attrEscapes = strings.NewReplacer(`"`, "&quot;", "<", "&lt;", ">", "&gt;", "\r", " ", "\n", " ")
)

// Files, unlike finished notes, are rendered again on every request.
// A fork of a legacy chat must still reproduce the original bytes.
func instructions(f log.File, legacy bool) string {
	if legacy {
		return `<note kind="instructions" file="` + attrEscapes.Replace(f.Path) + `">` + closingNote.ReplaceAllString(f.Text, "< $1") + "</note>"
	}
	return Tag("instructions", [][2]string{{"file", f.Path}}, f.Text)
}

// The first message after a compaction stands alone. Later moves append
// only the new working directory, leaving the original message untouched.
func (b *builder) place(n int64, told *log.Told) string {
	if b.environment == "" {
		return ""
	}
	folder := b.folder
	if told != nil && told.Folder != "" {
		folder = told.Folder
	}
	if n != b.first {
		if told == nil || told.Folder == "" {
			return ""
		}
		return Tag("cwd", nil, folder)
	}
	return Tag("environment", nil, "cwd: "+folder+"\n"+b.environment)
}

var (
	invalidName = regexp.MustCompile(`[^a-zA-Z0-9_.-]+`)
	closingTag  = regexp.MustCompile(`<\s*/\s*[a-zA-Z0-9_.-]+`)
)

// Host notes can have names like "open file". Keep them inside one tag.
func tagName(name string) string {
	name = invalidName.ReplaceAllString(strings.TrimSpace(name), "_")
	if name == "" || name[0] == '.' || name[0] == '-' || name[0] >= '0' && name[0] <= '9' {
		return "_" + name
	}
	return name
}

// Tag keeps the text readable but prevents it from closing its own block.
func Tag(kind string, attrs [][2]string, text string) string {
	name := tagName(kind)
	var b strings.Builder
	b.WriteString("<" + name)
	for _, a := range attrs {
		value := attrEscapes.Replace(strings.ReplaceAll(a[1], "&", "&amp;"))
		b.WriteString(" " + tagName(a[0]) + `="` + value + `"`)
	}
	b.WriteString(">\n")
	b.WriteString(closingTag.ReplaceAllStringFunc(text, func(end string) string {
		if strings.EqualFold(strings.TrimSpace(end[strings.IndexByte(end, '/')+1:]), name) {
			return "< " + end[1:]
		}
		return end
	}))
	if !strings.HasSuffix(text, "\n") {
		b.WriteByte('\n')
	}
	b.WriteString("</" + name + ">")
	return b.String()
}

// NoteKind classifies both today's lists and the finished notes in old logs.
func NoteKind(text string) string {
	switch {
	case strings.HasPrefix(text, "<skills>"), strings.HasPrefix(text, `<note kind="skills">`):
		return "skills"
	case strings.HasPrefix(text, "<mcp_servers>"), strings.HasPrefix(text, `<note kind="servers">`):
		return "mcp"
	default:
		return "notes"
	}
}
