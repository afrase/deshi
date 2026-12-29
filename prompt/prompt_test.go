package prompt

import (
	"errors"
	"strings"
	"testing"
)

func TestRender(t *testing.T) {
	data := Data{Folder: "/{date}/{{.OS}}", OS: "linux", Date: "2026-12-25"}
	const text = `{{if eq .OS "linux"}}{folder} {{.Folder | printf "%s"}} {{"{date}"}}{{else}}else{{end}}`
	if got, err := System(text, data); err != nil || got != data.Folder+" "+data.Folder+" {date}" {
		t.Errorf("system: %q, %v", got, err)
	}
	if got, err := Render(text, data); err != nil || got != "{folder} "+data.Folder+" {date}" {
		t.Errorf("instructions: %q, %v", got, err)
	}
	if got, err := Render(`{{with .Date}}{{.}} {{$.OS}}{{end}}`, data); err != nil || got != data.Date+" linux" {
		t.Errorf("with: %q, %v", got, err)
	}
}

func TestCheck(t *testing.T) {
	for _, text := range []string{
		`{{private}}`, `{{.Private}}`, `{{(.).Private}}`, `{{if .InGit}}{{else}}{{$.Private}}{{end}}`, `{{if not (eq .Private "")}}x{{end}}`,
		`{{range 1000000000}}{{end}}`, `{{template "prompt"}}`, `{{define "private"}}x{{end}}`,
	} {
		if err := Check(text); err == nil || strings.Contains(strings.ToLower(err.Error()), "private") {
			t.Errorf("%s: %v", text, err)
		}
	}
	for _, text := range []string{`{{private}}`, `{{.Private}}`, `{{index "private" 99}}`} {
		got, err := Render("abc\n"+text, Data{})
		if got != "" || err == nil || !strings.Contains(err.Error(), "line 2") || strings.Contains(strings.ToLower(err.Error()), "private") {
			t.Errorf("%s: %q, %v", text, got, err)
		}
	}
	if got, err := Render(`{{printf "%300000s" .Date}}`, Data{}); got != "" || !errors.Is(err, errLong) {
		t.Errorf("got %d bytes, %v", len(got), err)
	}
}
