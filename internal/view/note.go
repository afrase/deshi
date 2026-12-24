package view

import (
	"regexp"
	"strings"
)

var (
	closingNote = regexp.MustCompile(`(?i)<(\s*/\s*note)`)
	attrEscapes = strings.NewReplacer(`"`, "&quot;", "<", "&lt;", ">", "&gt;", "\r", " ", "\n", " ")
)

// Note writes what the program tells the model, in the form the system
// text explains. A closing tag inside text is broken up, so that a file
// can't end its note and go on as if it were the user.
//
// Chats are built again from their log with this form: changing it changes
// what running chats have already sent.
func Note(kind string, attrs [][2]string, text string) string {
	var b strings.Builder
	b.WriteString(`<note kind="` + attrEscapes.Replace(kind) + `"`)
	for _, a := range attrs {
		b.WriteString(" " + a[0] + `="` + attrEscapes.Replace(a[1]) + `"`)
	}
	b.WriteString(">" + closingNote.ReplaceAllString(text, "< $1") + "</note>")
	return b.String()
}
