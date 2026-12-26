package project

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tree makes files in a new folder without a link in its path. A name that ends
// in a slash is a folder, and TOP in a text is the new one.
func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	top, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	for name, text := range files {
		path := filepath.Join(top, name)
		if strings.HasSuffix(name, "/") {
			must(t, os.MkdirAll(path, 0o700))
			continue
		}
		must(t, os.MkdirAll(filepath.Dir(path), 0o700))
		must(t, os.WriteFile(path, []byte(strings.ReplaceAll(text, "TOP", top)), 0o600))
	}
	return top
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestRepository(t *testing.T) {
	top := tree(t, map[string]string{"shop/.git/": "", "shop/oven/door/": "", "shop/flour/.git": "gitdir: elsewhere", "shop/flour/rye/": "", "none/a/": ""})
	for folder, want := range map[string]string{
		"shop": "shop", "shop/oven/door": "shop", "shop/flour/rye": "shop/flour", "none/a": "none/a",
	} {
		if got := Repository(filepath.Join(top, folder)); got != filepath.Join(top, want) {
			t.Errorf("%s is in %s", folder, got)
		}
	}
}

func TestHolds(t *testing.T) {
	top := tree(t, map[string]string{"users/ida/garden/": "", "users/ben/": ""})
	must(t, os.Symlink("users/ida", top+"/home"))
	for _, home := range []string{"users/ida", "home"} {
		for folder, want := range map[string]bool{
			".": true, "users": true, "users/ida": true, "home": true, "users/ida/garden": false, "users/ben": false, "gone": false,
		} {
			if got := Holds(filepath.Join(top, folder), filepath.Join(top, home)); got != want {
				t.Errorf("%s, with the home folder %s: %v", folder, home, got)
			}
		}
	}
	if Holds("/", "") {
		t.Error("no home folder is somewhere")
	}
}

// These are the files as git writes them. With git itself the tests of the
// servers make some.
func TestMainWorktree(t *testing.T) {
	top := tree(t, map[string]string{
		"shop/.git/worktrees/left/gitdir": "TOP/left/.git\n", "shop/.git/worktrees/left/commondir": "../..\n",
		"left/.git":                       "gitdir: TOP/shop/.git/worktrees/left\n",
		"bare.git/worktrees/right/gitdir": "TOP/right/.git\n", "bare.git/worktrees/right/commondir": "../..\n",
		"right/.git":               "gitdir: ../bare.git/worktrees/right\n",
		"liar/.git":                "gitdir: TOP/shop/.git/worktrees/left\n",
		"shop/.git/modules/flour/": "", "shop/flour/.git": "gitdir: ../.git/modules/flour\n",
		"pruned/.git": "gitdir: TOP/shop/.git/worktrees/pruned\n",
		"none/":       "",
	})
	for folder, want := range map[string]string{
		"pruned": "pruned", "shop": "shop", "left": "shop", "right": "bare.git", "liar": "liar", "shop/flour": "shop/flour", "none": "none",
	} {
		if got := MainWorktree(filepath.Join(top, folder)); got != filepath.Join(top, want) {
			t.Errorf("the main one of %s is %s", folder, got)
		}
		if err := RepositoryAway(filepath.Join(top, folder)); err != nil {
			t.Errorf("%s: %v", folder, err)
		}
	}

	must(t, os.Rename(top+"/shop", top+"/away"))
	if err := RepositoryAway(top + "/left"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("without its repository: %v", err)
	}
	if err := RepositoryAway(top + "/away/flour"); err != nil {
		t.Errorf("a submodule: %v", err)
	}
}
