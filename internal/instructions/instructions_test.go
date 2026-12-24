package instructions

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// tree makes files in a new folder, which has no link in its path. A name
// that ends in a slash is a folder.
func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range files {
		path := filepath.Join(top, name)
		if strings.HasSuffix(name, "/") {
			must(t, os.MkdirAll(path, 0o700))
			continue
		}
		must(t, os.MkdirAll(filepath.Dir(path), 0o700))
		must(t, os.WriteFile(path, []byte(text), 0o600))
	}
	return top
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// read gives what was read as "path: text", the paths from top on.
func read(t *testing.T, top, folder string) []string {
	t.Helper()
	files, err := Read(filepath.Join(top, folder), MaxAll)
	must(t, err)
	return short(t, top, files)
}

func short(t *testing.T, top string, files []File) []string {
	t.Helper()
	var all []string
	for _, f := range files {
		path, err := filepath.Rel(top, f.Path)
		must(t, err)
		all = append(all, path+": "+f.Text)
	}
	return all
}

func want(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestFromTheTopDown(t *testing.T) {
	top := tree(t, map[string]string{
		"AGENTS.md":                    "above the repository",
		"shop/.git/":                   "",
		"shop/AGENTS.md":               "bake",
		"shop/CLAUDE.md":               "not read beside the other",
		"shop/oven/CLAUDE.md":          "heat",
		"shop/oven/door/notes.md":      "no name for this",
		"shop/oven/door/hinge/":        "",
		"shop/oven/door/AGENTS.md":     " \n",
		"shop/garden/AGENTS.md":        "beside the way",
		"shop/oven/door/hinge/oil.txt": "",
	})
	want(t, read(t, top, "shop/oven/door/hinge"), "shop/AGENTS.md: bake", "shop/oven/CLAUDE.md: heat")
	want(t, read(t, top, "shop"), "shop/AGENTS.md: bake")

	// A chat's folder can be a link into a repository.
	must(t, os.Symlink("shop/oven", filepath.Join(top, "link")))
	want(t, read(t, top, "link"), "shop/AGENTS.md: bake", "shop/oven/CLAUDE.md: heat")
}

func TestNoRepository(t *testing.T) {
	top := tree(t, map[string]string{"AGENTS.md": "above", "shop/AGENTS.md": "bake", "empty/": ""})
	want(t, read(t, top, "shop"), "shop/AGENTS.md: bake")
	want(t, read(t, top, "empty"))
	if _, err := Read(filepath.Join(top, "gone"), MaxAll); err == nil {
		t.Error("a folder that is gone gave no error")
	}
}

// In a worktree and in a submodule .git is a file.
func TestGitFile(t *testing.T) {
	top := tree(t, map[string]string{
		".git/": "", "AGENTS.md": "the repository around it",
		"flour/.git": "gitdir: ../.git/modules/flour\n", "flour/AGENTS.md": "sift", "flour/rye/": "",
	})
	want(t, read(t, top, "flour/rye"), "flour/AGENTS.md: sift")
}

func TestLinks(t *testing.T) {
	top := tree(t, map[string]string{
		"secret.txt": "not for the model",
		"shop/.git/": "", "shop/docs/agents.txt": "bake", "shop/oven/CLAUDE.md": "heat", "shop/door/": "",
	})
	must(t, os.Symlink("docs/agents.txt", top+"/shop/AGENTS.md"))
	want(t, read(t, top, "shop"), "shop/AGENTS.md: bake")

	// One that leads out is named in the error. CLAUDE.md stands in for it.
	for _, target := range []string{"../../secret.txt", filepath.Join(top, "secret.txt")} {
		link := top + "/shop/oven/AGENTS.md"
		must(t, os.Symlink(target, link))
		files, err := Read(top+"/shop/oven", MaxAll)
		want(t, short(t, top, files), "shop/AGENTS.md: bake", "shop/oven/CLAUDE.md: heat")
		if err == nil || !strings.Contains(err.Error(), link) {
			t.Errorf("a link to %s: %v", target, err)
		}
		must(t, os.Remove(link))
	}
}

func TestPlainFilesOnly(t *testing.T) {
	top := tree(t, map[string]string{"AGENTS.md/": "", "CLAUDE.md": "bake"})
	files, err := Read(top, MaxAll)
	want(t, short(t, top, files), "CLAUDE.md: bake")
	if err == nil {
		t.Error("a folder in the file's place gave no error")
	}

	top = tree(t, nil)
	must(t, unix.Mkfifo(filepath.Join(top, "AGENTS.md"), 0o600))
	files, err = Read(top, MaxAll) // it would wait for ever
	if len(files) > 0 || err == nil {
		t.Errorf("a pipe gave %v, %v", files, err)
	}
}

func TestNotText(t *testing.T) {
	top := tree(t, map[string]string{"AGENTS.md": "rye\x00\xff\xfe bread"})
	want(t, read(t, top, "."), "AGENTS.md: rye?? bread")
}

func TestCut(t *testing.T) {
	long := "first\n" + strings.Repeat("knead the dough\n", 5000) + "last\n"
	top := tree(t, map[string]string{
		".git/": "", "AGENTS.md": long, "a/AGENTS.md": "short\n", "a/b/AGENTS.md": long,
		"a/b/c/AGENTS.md": strings.Repeat("ü", 40000),
	})
	for _, limit := range []int{1 << 30, MaxAll, 5000, 1500} {
		files, err := Read(top+"/a/b/c", limit)
		must(t, err)
		if len(files) != 4 {
			t.Fatalf("%d: %d files", limit, len(files))
		}
		all := 0
		for i, f := range files {
			all += len(f.Text)
			if len(f.Text) > MaxFile {
				t.Errorf("%d: %s has %d bytes", limit, f.Path, len(f.Text))
			}
			if i != 1 && !strings.Contains(f.Text, " bytes left out. All of it is in \""+f.Path+"\" ...]\n") {
				t.Errorf("%d: %s is cut and doesn't say so", limit, f.Path)
			}
		}
		if all > min(limit, MaxAll) || all < min(limit, MaxAll)*9/10 {
			t.Errorf("%d: %d bytes in all", limit, all)
		}
		if files[1].Text != "short\n" {
			t.Errorf("%d: the short one was cut: %q", limit, files[1].Text)
		}
		text := files[0].Text
		if !strings.HasPrefix(text, "first\n") || !strings.HasSuffix(text, "\nknead the dough\nlast\n") {
			t.Errorf("%d: %.40q ... %q", limit, text, text[len(text)-40:])
		}
	}

	// What the mark counts and what is there make the whole.
	files, err := Read(top, 5000)
	must(t, err)
	start, rest, _ := strings.Cut(files[0].Text, "[... ")
	count, end, _ := strings.Cut(rest, "...]\n")
	if left := len(long) - len(start) - len(end); !strings.HasPrefix(count, strconv.Itoa(left)+" bytes") {
		t.Errorf("%d bytes are left out, and it says %q", left, count)
	}

	files, err = Read(filepath.Join(top, "a"), 60)
	if err == nil || len(files) != 1 {
		t.Errorf("with no room for the mark: %v, %v", files, err)
	}
}
