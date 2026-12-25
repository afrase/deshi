package servers

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// offIn gives the names of a project's servers that are off.
func offIn(t *testing.T, s *Store, folder string) string {
	t.Helper()
	all, err := s.Project(folder, "")
	must(t, err)
	var off []string
	for _, server := range all {
		if server.Err != nil {
			t.Errorf("got %+v", server)
		}
		if server.Off {
			off = append(off, server.Name)
		}
	}
	return strings.Join(off, " ")
}

func TestTurnProject(t *testing.T) {
	s := newStore(t)
	folder, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	path := filepath.Join(folder, projectName)
	write(t, path, `{"mcpServers": {"oat": {"command": "oat"}, "rye": {"command": "rye", "enabled": false}}}`)
	write(t, s.Path(), `{"note": 1, "mcpServers": {"oat": {"command": "own"}}}`)
	project := read(t, path)
	for _, c := range []struct {
		name string
		on   bool
		off  string // then
		file string
	}{
		{"oat", false, "oat rye", `,"projectServers":{"` + folder + `":{"oat":false}}`},
		{"rye", true, "oat", `,"projectServers":{"` + folder + `":{"oat":false,"rye":true}}`},
		{"oat", true, "", `,"projectServers":{"` + folder + `":{"rye":true}}`},
		{"rye", false, "rye", `,"projectServers":{"` + folder + `":{"rye":false}}`},
		{"rye", true, "", `,"projectServers":{"` + folder + `":{"rye":true}}`},
	} {
		must(t, s.TurnProject(folder, "", c.name, c.on))
		if off := offIn(t, s, folder); off != c.off {
			t.Errorf("%s %v: %q are off", c.name, c.on, off)
		}
		if got, want := squeezed(t, s.Path()), `{"note":1,"mcpServers":{"oat":{"command":"own"}}`+c.file+`}`; got != want {
			t.Errorf("%s %v: got  %s\nwant %s", c.name, c.on, got, want)
		}
	}
	if listed(t, s)[0].Off {
		t.Error("the user's own one is off")
	}
	wantError(t, s.TurnProject(folder, "", "mill", false), `no server "mill"`)
	wantError(t, s.TurnProject(t.TempDir(), "", "oat", false), `no server "oat"`)
	if got := read(t, path); got != project {
		t.Errorf("the project's file is now %s", got)
	}

	// One that is removed and comes back is as the user left it.
	must(t, s.TurnProject(folder, "", "oat", false))
	must(t, s.RemoveProject(folder, "", "oat"))
	must(t, saveIn(s, folder, "oat", oat))
	if off := offIn(t, s, folder); off != "oat" {
		t.Errorf("then %q are off", off)
	}

	// Nothing is left of what is as the project has it.
	must(t, s.TurnProject(folder, "", "oat", true))
	must(t, saveIn(s, folder, "rye", oat))
	must(t, s.TurnProject(folder, "", "rye", true))
	if got, want := squeezed(t, s.Path()), `{"note":1,"mcpServers":{"oat":{"command":"own"}}}`; got != want {
		t.Errorf("at last %s", got)
	}
}

// git runs git as it is without a user's settings.
func git(t *testing.T, folder string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = folder
	cmd.Env = append(
		os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Ida", "GIT_AUTHOR_EMAIL=ida@garden.example", "GIT_COMMITTER_NAME=Ida", "GIT_COMMITTER_EMAIL=ida@garden.example",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %q: %v\n%s", args, err, out)
	}
}

// A repository is one project in all its worktrees and by all its paths, but a
// folder that only says that it is a worktree of it is not.
func TestTurnedOffInAllWorktrees(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("there is no git")
	}
	top := tree(t, map[string]string{"shop/oven/.mcp.json": "oven", "shop/.mcp.json": "shop", "other/": ""})
	shop := top + "/shop"
	git(t, shop, "init", "-q")
	git(t, shop, "add", ".")
	git(t, shop, "commit", "-q", "-m", "all")
	git(t, shop, "worktree", "add", "-q", shop+"/trees/new")
	git(t, top, "clone", "-q", "--bare", "shop", "bare.git")
	git(t, top+"/bare.git", "worktree", "add", "-q", top+"/left")
	git(t, top+"/bare.git", "worktree", "add", "-q", "-b", "right", top+"/right")
	must(t, os.Symlink("shop", top+"/link"))
	link := read(t, shop+"/trees/new/.git")
	write(t, top+"/other/.git", link)
	write(t, top+"/other/.mcp.json", read(t, shop+"/.mcp.json"))

	s := newStore(t)
	check := func(what string, want map[string]string) {
		t.Helper()
		for folder, off := range want {
			if got := offIn(t, s, filepath.Join(top, folder)); got != off {
				t.Errorf("%s: %q are off in %s", what, got, folder)
			}
		}
	}
	must(t, s.TurnProject(shop+"/trees/new", "", "shop", false))
	check("in a worktree", map[string]string{"shop": "shop", "shop/trees/new": "shop", "link": "shop", "shop/oven": "", "other": "", "left": ""})
	if got, want := squeezed(t, s.Path()), `{"projectServers":{"`+shop+`":{"shop":false}}}`; got != want {
		t.Errorf("the file has %s", got)
	}
	must(t, s.TurnProject(top+"/link", "", "shop", true))
	must(t, s.TurnProject(top+"/link/oven", "", "oven", false))
	check("over a link", map[string]string{"shop": "", "shop/trees/new": "", "shop/trees/new/oven": "oven", "shop/oven": "oven"})
	must(t, s.TurnProject(top+"/left", "", "shop", false))
	check("of a bare one", map[string]string{"left": "shop", "right": "shop", "shop": "", "left/oven": ""})

	// Most Macs don't tell names apart by their case.
	if _, err := os.Stat(top + "/SHOP"); err == nil {
		must(t, s.TurnProject(top+"/SHOP", "", "shop", false))
		must(t, s.TurnProject(top+"/SHOP/oven", "", "oven", true))
		check("in another case", map[string]string{"shop": "shop", "SHOP": "shop", "shop/oven": ""})
	}
}

// If nobody knows what the user has turned off, nothing of the project starts.
func TestTheChoicesCantBeRead(t *testing.T) {
	folder := t.TempDir()
	write(t, filepath.Join(folder, projectName), `{"mcpServers": {"oat": {"command": "oat"}, "bad": {"url": 7}}}`)
	top, err := filepath.EvalSymlinks(folder)
	must(t, err)
	for text, words := range map[string]string{
		"{\n" + madeUp:          "line 2 is not JSON",
		`{"projectServers": 5}`: `"projectServers" in it is not a JSON object`,
		`{"projectServers": {"` + top + `": ["oat"]}}`:          `is not a JSON object`,
		`{"projectServers": {"` + top + `": {"oat": "off"}}}`:   `"oat" of "` + top + `" in its "projectServers" has to be true or false`,
		`{"projectServers": {"` + top + `": {"rye": null}}}`:    `"rye" of`,
		`{"projectServers": {"/some/other": {"rye": "what?"}}}`: "",
	} {
		s := newStore(t)
		write(t, s.Path(), text)
		all, err := s.Project(folder, "")
		if words == "" {
			must(t, err)
			continue
		}
		wantError(t, err, words)
		if len(all) != 2 {
			t.Fatalf("got %+v", all)
		}
		wantError(t, all[0].Err, "nobody knows if you have turned it off: "+s.Path()+" can't be read: ")
		wantError(t, all[1].Err, "its url has to be a text")
		wantError(t, s.TurnProject(folder, "", "oat", true), words)
		if got := read(t, s.Path()); got != text {
			t.Errorf("the file is now %s", got)
		}
	}
}
