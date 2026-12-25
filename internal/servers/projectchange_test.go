package servers

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const oat = `{"command": "oat"}`

func saveIn(s *Store, folder, name, entry string) error {
	return s.SaveProjectEntry(folder, "", name, json.RawMessage(entry))
}

func modeOf(t *testing.T, path string) fs.FileMode {
	t.Helper()
	info, err := os.Lstat(path)
	must(t, err)
	return info.Mode()
}

// onlyThese checks that nothing was left in a folder.
func onlyThese(t *testing.T, folder string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(folder)
	must(t, err)
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("%s has %q, want %q", folder, got, want)
	}
}

// The one that counts is changed, and a new one is made where it counts.
func TestWhereAProjectIsChanged(t *testing.T) {
	for folder, want := range map[string]string{
		"shop/oven/door": "shop/oven", "shop/bed": "shop", "bare/a": "bare", "loose/a": "loose/a",
		"home/shed": "home/shed", // the home folder is a repository, and no project
	} {
		top := tree(t, map[string]string{
			"shop/.git/": "", "shop/.mcp.json": "shop", "shop/oven/.mcp.json": "oven", "shop/oven/door/": "", "shop/bed/": "",
			"bare/.git/": "", "bare/a/": "", "loose/a/": "", "home/.git/": "", "home/shed/": "",
		})
		s, home := newStore(t), filepath.Join(top, "home")
		must(t, s.SaveProjectEntry(filepath.Join(top, folder), home, "oat", json.RawMessage(oat)))
		if text := read(t, filepath.Join(top, want, projectName)); !strings.Contains(text, `"oat"`) {
			t.Errorf("%s: got %s", folder, text)
		}
		all, err := s.Project(filepath.Join(top, folder), home)
		if err != nil || all[len(all)-1].Name != "oat" {
			t.Errorf("%s: got %+v, %v", folder, all, err)
		}
	}
	top := tree(t, map[string]string{".git/": "", "home/": ""})
	for _, folder := range []string{top, top + "/home"} {
		wantError(t, newStore(t).SaveProjectEntry(folder, top+"/home", "oat", json.RawMessage(oat)), "is no project")
	}
	onlyThese(t, top, ".git", "home")
	onlyThese(t, top+"/home")
}

// Of a file that others wrote only one entry changes, and it looks as before.
func TestTheRestOfAProjectStays(t *testing.T) {
	s, folder := newStore(t), t.TempDir()
	path := filepath.Join(folder, projectName)
	write(t, path, "{\n\t\"$schema\": \"x\",\n\t\"mcpServers\": {\n\t\t\"shed\": {\n\t\t\t\"command\": 5,\n\t\t\t\"why\": \"<b>\"\n\t\t},\n"+
		"\t\t\"oven\": {\n\t\t\t\"command\": \"old\"\n\t\t}\n\t},\n\t\"after\": 1\n}\n")
	before := read(t, path)
	must(t, os.Chmod(path, 0o664))
	must(t, saveIn(s, folder, "oven", `{"note": 1, "command": "new"}`))
	if got, want := read(t, path), strings.Replace(before, `"command": "old"`, "\"note\": 1,\n\t\t\t\"command\": \"new\"", 1); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	must(t, saveIn(s, folder, "oat", oat))
	must(t, s.RemoveProject(folder, "", "oven"))
	must(t, s.RemoveProject(folder, "", "oat"))
	if got, want := squeezed(t, path), `{"$schema":"x","mcpServers":{"shed":{"command":5,"why":"<b>"}},"after":1}`; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if mode := modeOf(t, path); mode != 0o664 {
		t.Errorf("the mode is %v", mode)
	}
	wantError(t, s.RemoveProject(folder, "", "oat"), `no server "oat"`)
	onlyThese(t, folder, projectName)
}

// The entry comes back as it was given, but for a type that others need.
func TestAProjectsEntry(t *testing.T) {
	s, folder := newStore(t), t.TempDir()
	for _, c := range []struct{ entry, want string }{
		{`{"command":"oat","timeout":60000}`, `{"command":"oat","timeout":60000}`},
		{`{"url":"https://oat.example","timeout":500}`, `{"type":"http","url":"https://oat.example","timeout":500}`},
		{`{"url":"https://oat.example","type":null}`, `{"type":"http","url":"https://oat.example"}`},
		{`{"url":"https://oat.example","type":"streamable-http"}`, `{"url":"https://oat.example","type":"streamable-http"}`},
	} {
		must(t, saveIn(s, folder, "oat", c.entry))
		all, err := s.Project(folder, "")
		must(t, err)
		if got := squeezedText(t, string(all[0].Entry())); got != c.want {
			t.Errorf("%s gave %s", c.entry, got)
		}
	}
	path := filepath.Join(folder, projectName)
	if mode := modeOf(t, path); mode&0o600 != 0o600 || mode&^0o644 != 0 {
		t.Errorf("a new file has the mode %v", mode)
	}
	before := read(t, path)
	for entry, words := range map[string]string{
		`{"type": "sse", "url": "https://oat.example"}`:   "isn't supported",
		`{"command": ["` + madeUp + `"]}`:                 "its command has to be a text",
		`{"command": `:                                    "line 1 is not JSON",
		`{"command": "` + strings.Repeat("x", maxProject): "is not JSON",
	} {
		wantError(t, saveIn(s, folder, "oat", entry), words)
	}
	wantError(t, saveIn(s, folder, "oat", `{"command": "`+strings.Repeat("x", maxProject)+`"}`), "would be larger than 256 KB")
	wantError(t, saveIn(s, folder, "Pan-try", oat), "is taken by the program itself")
	wantError(t, saveIn(s, "shop", "oat", oat), "not an absolute path")
	if got := read(t, path); got != before {
		t.Errorf("then the file is %s", got)
	}
}

func squeezedText(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "text")
	write(t, path, text)
	return squeezed(t, path)
}

// What can't be read is left alone, and so is all that is not in the repository.
func TestAProjectThatIsNotChanged(t *testing.T) {
	for words, put := range map[string]func(top, path string) error{
		"escapes":           func(_, path string) error { return os.Symlink("../secret.json", path) },
		"escapes from":      func(top, path string) error { return os.Symlink(top+"/secret.json", path) },
		"a link to nothing": func(_, path string) error { return os.Symlink("gone.json", path) },
		"line 2 is not JSON": func(_, path string) error {
			return os.WriteFile(path, []byte("{\n"+madeUp), 0o600)
		},
	} {
		top := tree(t, map[string]string{"secret.json": "secret", "shop/.git/": "", "shop/a/": "", "shop/a/b/.mcp.json": "b"})
		secret, path := read(t, top+"/secret.json"), top+"/shop/"+projectName
		must(t, put(top, path))
		s := newStore(t)
		for name, err := range map[string]error{
			"save": saveIn(s, top+"/shop/a", "oat", oat), "remove": s.RemoveProject(top+"/shop/a", "", "secret"),
			"turn": s.TurnProject(top+"/shop/a", "", "secret", false),
		} {
			wantError(t, err, words)
			if err != nil && strings.Contains(err.Error(), madeUp) {
				t.Errorf("%s: %v", name, err)
			}
		}
		if got := read(t, top+"/secret.json"); got != secret {
			t.Errorf("the file outside is now %s", got)
		}
		onlyThese(t, top+"/shop", ".git", projectName, "a")
	}
}

func TestAProjectsLink(t *testing.T) {
	top := tree(t, map[string]string{"shop/.git/": "", "shop/kept/real.json": "shop", "shop/a/": ""})
	path := top + "/shop/a/" + projectName
	must(t, os.Symlink("../kept/real.json", path))
	must(t, os.Chmod(top+"/shop/kept/real.json", 0o640))
	must(t, saveIn(newStore(t), top+"/shop/a", "oat", oat))
	if modeOf(t, path).Type() != fs.ModeSymlink || !strings.Contains(read(t, top+"/shop/kept/real.json"), `"oat"`) {
		t.Errorf("the link is now %v", modeOf(t, path))
	}
	if mode := modeOf(t, top+"/shop/kept/real.json"); mode != 0o640 {
		t.Errorf("the mode is %v", mode)
	}
	onlyThese(t, top+"/shop/kept", "real.json")
}

func TestManyChangeAProject(t *testing.T) {
	s, folder := newStore(t), t.TempDir()
	names := strings.Fields("a b c d e f g h")
	var all sync.WaitGroup
	for _, name := range names {
		all.Go(func() {
			own := New(s.home)
			if err := saveIn(own, folder, name, oat); err != nil {
				t.Error(err)
			}
			if err := own.TurnProject(folder, "", name, false); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	servers, err := s.Project(folder, "")
	if err != nil || len(servers) != len(names) {
		t.Errorf("got %+v, %v", servers, err)
	}
	for _, server := range servers {
		if !server.Off {
			t.Errorf("%s is on", server.Name)
		}
	}
}

// The tools of a server that was removed are not kept.
func TestAProjectsToolsAreForgotten(t *testing.T) {
	s, folder := newStore(t), t.TempDir()
	must(t, saveIn(s, folder, "oat", oat))
	all, err := s.Project(folder, "")
	must(t, err)
	must(t, s.KeepTools(all[0], Tools{Tools: []Tool{{Name: "bake"}}}))
	must(t, s.RemoveProject(folder, "", "oat"))
	if lists := s.readTools().Lists; len(lists) != 0 {
		t.Errorf("there is still %+v", lists)
	}
}
