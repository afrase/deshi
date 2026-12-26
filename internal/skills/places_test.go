package skills

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestPlaces(t *testing.T) {
	top := tree(t, map[string]string{"home/": "", "shop/.git/": "", "shop/oven/door/": "", "none/a/": "", "link": "-> shop/oven"})
	s := newStore(t, top)
	own := []string{"home/.agents/skills *", "home/.claude/skills"}
	shop := []string{"shop/.agents/skills * P", "shop/.claude/skills P"}
	oven := []string{"shop/oven/.agents/skills * P", "shop/oven/.claude/skills P"}
	want(t, "in a repository", placesIn(t, s, top, top+"/link"), append(append(oven, shop...), own...)...)
	want(t, "at its top", placesIn(t, s, top, top+"/shop"), append(shop, own...)...)
	want(t, "in none", placesIn(t, s, top, top+"/none/a"), append([]string{"none/a/.agents/skills * P", "none/a/.claude/skills P"}, own...)...)
	want(t, "without a folder", placesIn(t, s, top, ""), own...)
	want(t, "without a home folder", placesIn(t, New(top, ""), top, ""))
	want(t, "with half a one", placesIn(t, New(top, "home"), top, ""))

	for _, folder := range []string{"shop", top + "/gone"} {
		places, err := s.Places(folder)
		if err == nil || len(places) != len(own) {
			t.Errorf("%s: got %v, %v", folder, places, err)
		}
	}
}

// Some have their home folder in a repository. What is there is the user's own all
// the same.
func TestTheHomeFolderIsNoProject(t *testing.T) {
	top := tree(t, map[string]string{"home/.git/": "", "home/garden/bed/": ""})
	s := newStore(t, top)
	own := []string{"home/.agents/skills *", "home/.claude/skills"}
	want(t, "the home folder", placesIn(t, s, top, top+"/home"), own...)
	want(t, "the one above", placesIn(t, s, top, top), own...)
	want(t, "below it", placesIn(t, s, top, top+"/home/garden/bed"), append([]string{
		"home/garden/bed/.agents/skills * P", "home/garden/bed/.claude/skills P", "home/garden/.agents/skills * P", "home/garden/.claude/skills P",
	}, own...)...)
}

// worktree gives the files by which git knows the folder left as a worktree of main.
func worktree(main, left string) map[string]string {
	name := filepath.Base(left)
	return map[string]string{
		left + "/.git": "gitdir: TOP/" + main + "/.git/worktrees/" + name + "\n",
		main + "/.git/worktrees/" + name + "/gitdir":    "TOP/" + left + "/.git\n",
		main + "/.git/worktrees/" + name + "/commondir": "../..\n",
	}
}

// What git doesn't keep is missing in a worktree, so the main one has it. That goes
// for each of the two folders.
func TestPlacesInAWorktree(t *testing.T) {
	files := worktree("shop", "left")
	files["left/oven/"] = ""
	files["shop/.agents/skills/proof/SKILL.md"] = ""
	files["shop/oven/.agents/skills/heat/SKILL.md"] = ""
	files["home/"] = ""
	top := tree(t, files)
	s := newStore(t, top)
	own := []string{"home/.agents/skills *", "home/.claude/skills"}
	oven := []string{"left/oven/.agents/skills * P", "left/oven/.claude/skills P"}
	want(t, "one is missing", placesIn(t, s, top, top+"/left/oven"), append(append(oven, "shop/.agents/skills * P", "left/.claude/skills P"), own...)...)
	want(t, "its skill", told(top, list(t, s, top+"/left/oven")), "proof: shop/.agents/skills/proof")
	put(t, top, "left/.agents/skills/", "")
	put(t, top, "shop/.claude/skills/", "")
	want(t, "the other one is", placesIn(t, s, top, top+"/left"), append([]string{"left/.agents/skills * P", "shop/.claude/skills P"}, own...)...)

	// While the main one is away, nobody knows what it has.
	must(t, os.RemoveAll(top+"/left/.agents"))
	must(t, os.Rename(top+"/shop", top+"/away"))
	places, err := s.Places(top + "/left")
	must(t, err)
	if len(places) != 4 {
		t.Fatalf("got %v", places)
	}
	for i, p := range places {
		if away := errors.Is(p.Err, fs.ErrNotExist); away != p.Project || i < 2 && !strings.HasPrefix(p.Folder, top+"/left/") {
			t.Errorf("while the main one is away: %s, %v", p.Folder, p.Err)
		}
	}
	put(t, top, "left/.agents/skills/", "")
	want(t, "one of its own is no matter", placesIn(t, s, top, top+"/left")[:1], "left/.agents/skills * P")

	files = worktree("home", "left")
	files["home/.agents/skills/proof/SKILL.md"] = ""
	top = tree(t, files)
	want(t, "of a home folder", placesIn(t, newStore(t, top), top, top+"/left"), append([]string{"left/.agents/skills * P", "left/.claude/skills P"}, own...)...)
}

func TestPlacesThatCantBeRead(t *testing.T) {
	top := tree(t, map[string]string{
		"home/.agents": "a file", "home/.claude": "-> TOP/away/claude",
		"shop/.agents/skills": "-> ../away", "shop/.claude/skills": "a file",
		"mill/.claude/": "", "mill/.agents/skills/proof/SKILL.md": "",
	})
	must(t, unix.Mkfifo(top+"/mill/.claude/skills", 0o600)) // it would wait for ever
	s := newStore(t, top)
	want(t, "the shop", placesIn(t, s, top, top+"/shop"),
		"shop/.agents/skills * P it is a link to nothing", "shop/.claude/skills P not a directory",
		"home/.agents/skills *", "home/.claude/skills it is a link to nothing",
	)
	want(t, "the mill", placesIn(t, s, top, top+"/mill")[:2], "mill/.agents/skills * P", "mill/.claude/skills P not a directory")
	want(t, "what is there", told(top, list(t, s, top+"/mill")), "proof: mill/.agents/skills/proof")

	if os.Getuid() == 0 {
		t.Skip("root may read everything")
	}
	must(t, os.Chmod(top+"/mill/.agents", 0))
	t.Cleanup(func() { must(t, os.Chmod(top+"/mill/.agents", 0o700)) })
	want(t, "a locked one", placesIn(t, s, top, top+"/mill")[:1], "mill/.agents/skills * P permission denied")
}

func TestTooManyEntries(t *testing.T) {
	top := tree(t, map[string]string{"home/.agents/skills/proof/SKILL.md": ""})
	folder := top + "/home/.agents/skills"
	for i := range maxEntries - 1 {
		must(t, os.WriteFile(filepath.Join(folder, fmt.Sprintf("note-%d", i)), nil, 0o600))
	}
	s := newStore(t, top)
	want(t, "as many as may be", told(top, list(t, s, "")), "proof: home/.agents/skills/proof")
	must(t, os.WriteFile(filepath.Join(folder, "one-more"), nil, 0o600))
	want(t, "one more", placesIn(t, s, top, "")[:1], "home/.agents/skills * it has more than 2000 entries")
	want(t, "then", told(top, list(t, s, "")))
}
