package skills

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// tree makes files in a new folder without a link in its path. A name that ends in
// a slash is a folder. A text that begins with "-> " is a link, and TOP in it is the
// new folder. A SKILL.md with nothing in it gets a description.
func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	top, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	for name, text := range files {
		put(t, top, name, text)
	}
	return top
}

func put(t *testing.T, top, name, text string) {
	t.Helper()
	path := filepath.Join(top, name)
	if strings.HasSuffix(name, "/") {
		must(t, os.MkdirAll(path, 0o700))
		return
	}
	must(t, os.MkdirAll(filepath.Dir(path), 0o700))
	if to, link := strings.CutPrefix(text, "-> "); link {
		must(t, os.Symlink(strings.ReplaceAll(to, "TOP", top), path))
		return
	}
	if text == "" && filepath.Base(name) == fileName {
		text = "---\ndescription: Bakes.\n---\n"
	}
	must(t, os.WriteFile(path, []byte(strings.ReplaceAll(text, "TOP", top)), 0o600))
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wantError(t *testing.T, err error, words string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), words) {
		t.Errorf("got %v, want an error with %q", err, words)
	}
}

func want(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s: got\n  %s\nwant\n  %s", what, strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// newStore has its switches in a folder of its own, and top/home as the home folder.
func newStore(t *testing.T, top string) *Store {
	t.Helper()
	return New(filepath.Join(t.TempDir(), "deshi"), filepath.Join(top, "home"))
}

func list(t *testing.T, s *Store, folder string) []Found {
	t.Helper()
	all, _, err := s.List(folder)
	must(t, err)
	return all
}

// told writes each skill down as "name: folder", with what keeps it from use. The
// folders are those below top.
func told(top string, all []Found) []string {
	var lines []string
	for _, f := range all {
		line := f.Name + ": " + filepath.Dir(f.File)
		if f.HiddenBy != "" {
			line += ", hidden by " + filepath.Dir(f.HiddenBy)
		}
		if f.Off {
			line += ", off"
		}
		if f.Err != nil {
			line += fmt.Sprintf(", %v", f.Err)
		}
		if f.Away {
			line += ", away"
		}
		lines = append(lines, strings.ReplaceAll(line, top+"/", ""))
	}
	return lines
}

// placesIn writes each place down, with a star if it is shared and a P if it is a
// project's.
func placesIn(t *testing.T, s *Store, top, folder string) []string {
	t.Helper()
	places, err := s.Places(folder)
	must(t, err)
	var lines []string
	for _, p := range places {
		line := strings.TrimPrefix(p.Folder, top+"/")
		if p.Shared {
			line += " *"
		}
		if p.Project {
			line += " P"
		}
		if p.Err != nil {
			line += " " + p.Err.Error()
		}
		lines = append(lines, line)
	}
	return lines
}
