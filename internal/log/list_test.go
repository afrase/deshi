package log

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestList(t *testing.T) {
	root := t.TempDir()
	if infos, err := List(filepath.Join(root, "none"), ""); err != nil || infos != nil {
		t.Errorf("without a folder: %v, %v", infos, err)
	}
	old, _ := newChat(t, root)
	fork, first, err := Create(root, Session{Folder: "/src/shed", From: &From{ID: filepath.Base(old), At: 3}})
	if err != nil {
		t.Fatal(err)
	}
	defer closeLog(t, fork)
	appendTo(t, fork, Input{Notes: []string{"<note>no title</note>"}})
	appendTo(t, fork, Input{Text: strings.Repeat("é", 300)})
	newer := time.Now().Add(time.Minute).Truncate(time.Second)
	if err := os.Chtimes(filepath.Join(fork.Dir(), fileName), newer, newer); err != nil {
		t.Fatal(err)
	}
	// Three that are no chats yet or any more.
	for name, data := range map[string]string{"empty": "", "torn": `{"n":1`, "odd": "what\n"} {
		if err := os.Mkdir(filepath.Join(root, name), 0o700); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(root, name), []byte(data))
	}

	infos, err := List(root, "")
	if err != nil || len(infos) != 2 {
		t.Fatalf("%+v, %v", infos, err)
	}
	want := Info{
		ID: filepath.Base(fork.Dir()), Folder: "/src/shed", From: filepath.Base(old),
		Title: strings.Repeat("é", 100), Created: first.Time, Updated: newer,
	}
	if !infos[0].Updated.Equal(newer) {
		t.Errorf("updated %v, want %v", infos[0].Updated, newer)
	}
	infos[0].Updated = newer
	if infos[0] != want {
		t.Errorf("got %+v\nwant %+v", infos[0], want)
	}
	if got := infos[1].Title; got != `Water the "roses" and the thyme ☘` {
		t.Errorf("the title is %q", got)
	}
	infos, err = List(root, "/src/garden")
	if err != nil || len(infos) != 1 || infos[0].Folder != "/src/garden" {
		t.Errorf("of one folder: %+v, %v", infos, err)
	}
}

func TestTitleIsOfTheMessageThatCounts(t *testing.T) {
	bake, plant := Input{Text: "Bake"}, Input{Text: "Plant"}
	// The bodies begin at record 2.
	for name, c := range map[string]struct {
		bodies []Body
		want   string
	}{
		"the first one":              {[]Body{bake, Reply{Text: "Yes"}, plant}, "Bake"},
		"taken back":                 {[]Body{bake, End{}, Rewind{To: 1}, plant, Reply{Text: "Yes"}}, "Plant"},
		"taken back after some text": {[]Body{bake, Reply{Text: "Ye", Cut: true}, Rewind{To: 1}, plant}, "Plant"},
		"and nothing since":          {[]Body{bake, End{}, Rewind{To: 1}}, ""},
		"taken back and undone":      {[]Body{bake, End{}, Rewind{To: 1}, Rewind{To: 3, Undo: true}, plant}, "Bake"},
		"a later one taken back":     {[]Body{bake, plant, Rewind{To: 2}}, "Bake"},
	} {
		l, _, err := Create(t.TempDir(), Session{})
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range c.bodies {
			appendTo(t, l, b)
		}
		closeLog(t, l)
		info, ok := readInfo(filepath.Join(l.Dir(), fileName))
		if !ok || info.Title != c.want {
			t.Errorf("%s: the title is %q, want %q", name, info.Title, c.want)
		}
	}
}
