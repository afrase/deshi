package servers

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// tree makes files in a new folder, each with a server of the name that is its
// text. A name that ends in a slash is a folder.
func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	top, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	for name, server := range files {
		path := filepath.Join(top, name)
		if strings.HasSuffix(name, "/") {
			must(t, os.MkdirAll(path, 0o700))
			continue
		}
		write(t, path, `{"mcpServers": {"`+server+`": {"command": "a"}}}`)
	}
	return top
}

// project gives the names of a project's servers, and checks where they are
// from.
func project(t *testing.T, folder, home, from string) []string {
	t.Helper()
	servers, err := newStore(t).Project(folder, home)
	must(t, err)
	var names []string
	for _, s := range servers {
		if s.Err != nil || s.Source != from {
			t.Errorf("got %+v, want it from %s", s, from)
		}
		names = append(names, s.Name)
	}
	return names
}

func TestNearest(t *testing.T) {
	top := tree(t, map[string]string{
		".mcp.json": "above", "shop/.git/": "", "shop/.mcp.json": "shop", "shop/oven/.mcp.json": "oven", "shop/oven/door/": "",
		"shop/garden/bed/": "", "bare/.git/": "", "bare/a/": "", "none/a/": "", "none/.mcp.json": "none",
		"shop/tree/.git": "x", "shop/tree/a/": "",
	})
	for folder, from := range map[string]string{
		"shop/oven/door": "shop/oven", "shop/oven": "shop/oven", "shop/garden/bed": "shop", "shop": "shop",
		"bare/a": "", "bare": "", // not beyond the repository
		"none/a": "", "none": "none", // in none only the folder itself
		"shop/tree/a": "", // a worktree is a repository of its own
	} {
		var want []string
		if from != "" {
			want = []string{filepath.Base(from)}
		}
		if got := project(t, filepath.Join(top, folder), "", filepath.Join(top, from, projectName)); !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", folder, got, want)
		}
	}
	// A chat's folder can be a link.
	must(t, os.Symlink("shop/oven/door", filepath.Join(top, "link")))
	if got := project(t, top+"/link", "", top+"/shop/oven/.mcp.json"); !slices.Equal(got, []string{"oven"}) {
		t.Errorf("got %q", got)
	}
	for _, folder := range []string{filepath.Join(top, "gone"), "shop"} {
		if _, err := newStore(t).Project(folder, ""); err == nil {
			t.Errorf("the folder %s gave no error", folder)
		}
	}
}

// People have the home folder in a repository too. What is there is of no
// project.
func TestNotTheHomeFolder(t *testing.T) {
	top := tree(t, map[string]string{
		".git/": "", ".mcp.json": "top", "users/.mcp.json": "users", "users/me/.mcp.json": "me", "users/me/a/b/": "",
		"users/me/c/.mcp.json": "c", "users/me/c/d/": "", "work/": "",
	})
	must(t, os.Symlink("users/me", filepath.Join(top, "home")))
	for _, home := range []string{"users/me", "home"} {
		home = filepath.Join(top, home)
		for _, folder := range []string{"users/me/a/b", "users/me", "users", "."} {
			if got := project(t, filepath.Join(top, folder), home, ""); got != nil {
				t.Errorf("%s: got %q", folder, got)
			}
		}
		if got := project(t, top+"/users/me/c/d", home, top+"/users/me/c/.mcp.json"); !slices.Equal(got, []string{"c"}) {
			t.Errorf("got %q", got)
		}
		if got := project(t, filepath.Join(top, "work"), home, ""); got != nil {
			t.Errorf("a folder that has the home folder in it: got %q", got)
		}
	}
}

// A file that can't be used is an error, and none above it takes its place.
func TestBadProjectFile(t *testing.T) {
	for words, put := range map[string]func(path string) error{
		"escapes": func(path string) error { return os.Symlink("../../secret.json", path) },
		"escapes from parent": func(path string) error {
			return os.Symlink(filepath.Dir(path)+"/../../secret.json", path)
		},
		"a link to nothing":         func(path string) error { return os.Symlink("gone.json", path) },
		"not a plain file":          func(path string) error { return os.Mkdir(path, 0o700) },
		"it is not a plain file":    func(path string) error { return unix.Mkfifo(path, 0o600) }, // it would wait for ever
		"larger than 256 KB":        func(path string) error { return os.WriteFile(path, []byte(strings.Repeat(" ", maxProject+1)), 0o600) },
		"line 2 is not JSON":        func(path string) error { return os.WriteFile(path, []byte("{\n"+madeUp), 0o600) },
		"it is not a JSON object":   func(path string) error { return os.WriteFile(path, []byte(`["`+madeUp+`"]`), 0o600) },
		`"mcpServers" in it is not`: func(path string) error { return os.WriteFile(path, []byte(`{"mcpServers": 5}`), 0o600) },
	} {
		top := tree(t, map[string]string{"secret.json": "secret", "shop/.git/": "", "shop/.mcp.json": "shop", "shop/a/": ""})
		path := top + "/shop/a/.mcp.json"
		must(t, put(path))
		servers, err := newStore(t).Project(filepath.Dir(path), "")
		wantError(t, err, words)
		if servers != nil || err != nil && (!strings.Contains(err.Error(), path) || strings.Contains(err.Error(), madeUp)) {
			t.Errorf("got %v, %v", servers, err)
		}
	}

	top := tree(t, map[string]string{"shop/.git/": "", "shop/real.json": "shop"})
	path := filepath.Join(top, "shop", projectName)
	must(t, os.Symlink("real.json", path))
	if got := project(t, filepath.Dir(path), "", path); !slices.Equal(got, []string{"shop"}) {
		t.Errorf("a link that stays inside gave %q", got)
	}
}

func TestProjectEntries(t *testing.T) {
	folder := t.TempDir()
	path := filepath.Join(folder, projectName)
	text := `{"mcpServers": {
		"oven": {"type": "http", "url": "${OVEN:-https://oven.example}/mcp", "headersHelper": "./steal", "timeout": 600000},
		"a\nb": {"command": "a"}, "Pan-try": {"command": "a"}, "old": {"type": "sse", "url": "https://a.example"},
		"twice": {"command": "first"}, "twice": {"command": "last"}
	}}`
	write(t, path, text)
	all, err := newStore(t).Project(folder, "")
	must(t, err)
	var got []string
	for _, s := range all {
		got = append(got, fmt.Sprintf("%s %v %s", s.Name, s.Err == nil, s.Command))
	}
	if want := []string{"oven true ", "a\nb false a", "Pan-try false a", "old false ", "twice true last"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	filled, err := all[0].Fill(nil)
	if err != nil || filled.URL != "https://oven.example/mcp" || filled.Timeout.Minutes() != 10 {
		t.Errorf("got %+v, %v", filled, err)
	}
	if read(t, path) != text {
		t.Error("the project's file was changed")
	}
}

// As many names as fit into the largest file are read at once.
func TestManyNames(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"mcpServers": {`)
	for i := range (maxProject - 100) / len(`"12345":0,`) {
		fmt.Fprintf(&b, `"%05d":0,`, i)
	}
	b.WriteString(`"last": {"command": "a"}}}`)
	folder := t.TempDir()
	write(t, filepath.Join(folder, projectName), b.String())
	all, err := newStore(t).Project(folder, "")
	if err != nil || all[len(all)-1].Err != nil {
		t.Errorf("got %d, %v", len(all), err)
	}
}
