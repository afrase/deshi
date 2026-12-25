package log

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// withFiles writes files into a chat's folder.
func withFiles(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("of "+name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFork(t *testing.T) {
	root := t.TempDir()
	dir, records := newChat(t, root) // ten records
	l, _ := open(t, dir)
	rye := Image{File: "img/rye.png", Type: "image/png"}
	for _, b := range []Body{
		Input{Text: "Look", Images: []Image{rye, rye, {File: "../secret"}, {File: "log.jsonl"}, {File: "img/gone.png"}}},
		Command{Call: "c1", Out: "out/c1.txt"},
		Compact{Images: []Image{{File: "img/oat.png"}}},
		Command{Call: "c2", Out: "out/c2.txt"},
		Result{Call: "c2", Images: []Image{{File: "img/bun.png"}, {File: "../secret"}}, Named: []string{"img/roll", "../secret"}, Out: "out/c3.txt"},
		Result{Call: "c2", Images: []Image{{File: "img/last.png"}}},
	} {
		records = append(records, appendTo(t, l, b))
	}
	withFiles(t, dir, "../secret", "img/rye.png", "img/oat.png", "img/bun.png", "img/roll", "img/last.png", "out/c1.txt", "out/c2.txt", "out/c3.txt")
	before := readFile(t, dir)

	options := Options{Model: "baker-1"}
	copied, err := Fork(t.Context(), dir, 15, Session{Folder: "/src/shed", From: &From{ID: filepath.Base(dir), At: 15}}, options)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(copied) != root || copied == dir {
		t.Errorf("it is in %s", copied)
	}
	fork, got := open(t, copied)
	first, ok := got[0].Body.(Session)
	if !ok || first.ID != filepath.Base(copied) || first.Folder != "/src/shed" || first.V != Version {
		t.Errorf("the first line is %+v", got[0])
	}
	if !reflect.DeepEqual(got[1:15], records[1:15]) || len(got) != 16 || !reflect.DeepEqual(got[15].Body, options) {
		t.Errorf("got %+v", got)
	}
	lines := func(data []byte) [][]byte { return bytes.SplitAfter(data, []byte("\n")) }
	if a, b := lines(before)[1:15], lines(readFile(t, copied))[1:15]; !reflect.DeepEqual(a, b) {
		t.Errorf("the lines are not the same:\n%s\n%s", bytes.Join(a, nil), bytes.Join(b, nil))
	}
	if fork.Calls() != 2 {
		t.Errorf("the next command would be number %d", fork.Calls()+1)
	}
	if !bytes.Equal(before, readFile(t, dir)) {
		t.Error("the old chat has changed")
	}

	// The files are its own: those of the lines up to there, and no others.
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, sub := range []string{"img", "out", "."} {
		entries, err := os.ReadDir(filepath.Join(copied, sub))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			names = append(names, filepath.Join(sub, e.Name()))
		}
	}
	if want := []string{"img/bun.png", "img/oat.png", "img/roll", "img/rye.png", "out/c1.txt", "out/c2.txt", "out/c3.txt", "img", "log.jsonl", "out"}; !reflect.DeepEqual(names, want) {
		t.Errorf("it has %q", names)
	}
	if data, err := os.ReadFile(filepath.Join(copied, "out", "c1.txt")); err != nil || string(data) != "of out/c1.txt" {
		t.Errorf("the output is %q, %v", data, err)
	}
}

func TestAForkFails(t *testing.T) {
	root := t.TempDir()
	dir, _ := newChat(t, root)
	newer := filepath.Join(root, "newer")
	if err := os.Mkdir(newer, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, newer, []byte(`{"n":1,"t":"2026-12-24T12:00:00Z","k":"session","v":99}`+"\n"))
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	l, _ := open(t, dir)
	appendTo(t, l, Command{Call: "c1", Out: "out/c1.txt"}) // 11
	for name, fork := range map[string]func() (string, error){
		"a record that isn't there": func() (string, error) { return Fork(t.Context(), dir, 12, Session{}) },
		"a newer format":            func() (string, error) { return Fork(t.Context(), newer, 1, Session{}) },
		"nobody waits for it":       func() (string, error) { return Fork(stopped, dir, 11, Session{}) },
	} {
		if copied, err := fork(); err == nil {
			t.Errorf("%s: made %s", name, copied)
		}
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 2 {
		t.Errorf("left are %v, %v", entries, err)
	}
}

func TestBring(t *testing.T) {
	dir := t.TempDir()
	in := func(name string) string { return filepath.Join(dir, name) }
	withFiles(t, dir, "a")
	if err := os.Symlink(in("a"), in("link")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".", "link", "none"} {
		if err := bring(in(name), in("b")); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := os.Lstat(in("b")); err == nil {
			t.Errorf("%s came along", name)
		}
	}
	if err := bring(in("a"), in("none/b")); err == nil {
		t.Error("a file went nowhere without a word")
	}
	if err := duplicate(in("a"), in("b"), 3); err != nil {
		t.Error(err)
	}
	if data, err := os.ReadFile(in("b")); err != nil || string(data) != "of " {
		t.Errorf("the copy has %q, %v", data, err)
	}
	if err := duplicate(in("a"), in("b"), 3); err == nil {
		t.Error("a file was written over")
	}
}

func TestHalfAForkIsNoChat(t *testing.T) {
	root := t.TempDir()
	dir, _ := newChat(t, root)
	if err := RemoveHalfDone(filepath.Join(root, "none"), 0); err != nil {
		t.Error(err)
	}
	old, young := filepath.Join(root, halfDone+"old"), filepath.Join(root, halfDone+"young")
	for _, half := range []string{old, young} {
		if err := os.CopyFS(half, os.DirFS(dir)); err != nil {
			t.Fatal(err)
		}
	}
	yesterday := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(old, yesterday, yesterday); err != nil {
		t.Fatal(err)
	}
	if infos, err := List(root, ""); err != nil || len(infos) != 1 {
		t.Errorf("the list has %+v, %v", infos, err)
	}
	if err := RemoveHalfDone(root, 24*time.Hour); err != nil {
		t.Error(err)
	}
	for path, stays := range map[string]bool{old: false, young: true, dir: true} {
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) == stays {
			t.Errorf("%s: %v", path, err)
		}
	}
}
