package engine

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/shell"
	"github.com/afrase/deshi/internal/view"
)

// Without what the records say now, a log of today is one of an older version. A
// host gets the same of it, and the model too.
func TestALogOfAnOlderVersion(t *testing.T) {
	const wrote = "rye\n[an image could not be kept]"
	calls := fake.Reply{
		fake.Command{Command: `rm "$DESHI_CHAT/out/c1.txt"; echo rye`},
		fake.Command{Command: `echo "` + fakeUnread + `"`},
		fake.Command{Command: `line=$(printf '\\377%.0s' {1..79}); for i in {1..250}; do printf "$line\n"; done`},
		uses(`{"server":"oven","tool":"clean","arguments":{}}`),
		lookAt("gone"),
	}
	b := newBakery(t, nil, calls, yes, yes)
	c := b.create()
	c.Serve(newOven(func(context.Context, string) (ToolResult, error) {
		return ToolResult{Text: wrote, Images: []Image{{Type: "image/png"}, png("loaf"), {Type: "image/png", Data: []byte("bun")}, {Type: "image/png"}}}, nil
	}))
	c.asks("Bake")
	today := c.closeAndCompare()
	results := resultsOf(today)
	for call, want := range map[string]CommandResult{
		"c1": {Reason: "its output can't be read: no such file or directory"},
		"c2": {Written: []string{fakeUnread}},
		"c4": {Written: []string{wrote}, Reason: "2 images could not be kept; an image was not shown to the model: it is no PNG, JPEG, GIF or WebP"},
	} {
		if r := results[call]; !slices.Equal(r.Written, want.Written) || r.Reason != want.Reason {
			t.Errorf("%s is %+v", call, r)
		}
	}
	bad := strings.Repeat("\uFFFD", 79) + "\n"
	if r := results["c3"]; len(r.Written) != 2 || strings.Trim(r.Written[0]+r.Written[1], "\uFFFD\n") != "" || !strings.HasPrefix(r.Written[0], bad) {
		t.Errorf("of the bad bytes there are %d parts", len(r.Written))
	}

	path := filepath.Join(c.dir, "log.jsonl")
	data, err := os.ReadFile(path)
	b.must(err)
	old := regexp.MustCompile(`,"written":\[(\[\d+,\d+\],?)*\]|,"missed":\[[^]]*\]`).ReplaceAll(data, nil)
	if strings.Contains(string(old), `"written":`) || strings.Contains(string(old), `"missed":`) || len(old) == len(data) {
		t.Fatal("it still says them")
	}
	b.must(os.WriteFile(path, old, 0o600))
	s, err := b.Open(t.Context(), c.id)
	b.must(err)
	c = b.watch(s)
	n := 0
	for e, err := range s.History(t.Context()) {
		b.must(err)
		if e.N > 0 && !reflect.DeepEqual(e, today[n]) {
			t.Errorf("it was\n%+v\nand is\n%+v", today[n], e)
		}
		n++
	}
	if n != len(today) {
		t.Errorf("there are %d events, not %d", n, len(today))
	}
	c.asks("And now?")
	b.checkPrefixes()
}

// Whatever a call wrote, an older record of it gives what one of today does. Only
// with many bad bytes nobody can say if the tool wrote a line of deshi's itself.
// Then that line stays, and all that the tool wrote does.
func TestOlderRecordsOfAnything(t *testing.T) {
	seed := rand.Uint64() //nolint:gosec // sample data
	t.Logf("seed %d", seed)
	random := rand.New(rand.NewPCG(seed, 0)) //nolint:gosec // sample data
	lines := []string{"rye\n", "\n", "é\n", fakeExit + "\n", fakeUnread + "\n", notKept(false) + "\n", notKept(true) + "\n", "\xff\x00\xe2\x82\n", strings.Repeat("\xff", 700) + "\n", strings.Repeat("y", 3000)}
	some := func() string {
		var text strings.Builder
		kinds, size := 1+random.IntN(len(lines)), random.IntN(20)
		if random.IntN(2) == 0 {
			size = random.IntN(2000)
		}
		for range size {
			text.WriteString(lines[random.IntN(kinds)])
		}
		return strings.TrimSuffix(text.String(), []string{"", "\n"}[random.IntN(2)])
	}
	pictures := []Image{{Type: "image/png"}, {Type: "application/pdf"}, png("loaf"), {Type: "image/png", Data: []byte("bun")}, {Type: "application/pdf", Data: []byte("%PDF")}}
	s := newBakery(t, nil).create()
	for i := range 300 {
		text := some()
		r := log.Result{Call: fmt.Sprintf("c%d", i), How: log.HowEnded, Bytes: int64(len(text))}
		limit := 1000 + random.IntN(shell.MaxText)
		if random.IntN(2) == 0 {
			path := filepath.Join(s.dir, outputFile(r.Call))
			s.b.must(os.WriteFile(path, []byte(text), 0o600))
			r.Text, r.Written = shell.Text(path, view.Shown(outputFile(r.Call)), fakeExit, limit)
		} else {
			var images []Image
			for range random.IntN(4) {
				images = append(images, pictures[random.IntN(len(pictures))])
			}
			s.keepText(&r, text, len(text), s.develop(s.sized(images, nil), &r), "[done in 0.1 s]", limit)
		}
		old := r
		old.Written, old.Missed = nil, nil
		if slices.Equal(written(old), written(r)) && reason(old) == reason(r) {
			continue
		}
		if len(r.Missed) == 0 || strings.Count(r.Text, "\uFFFD") < len(notKept(true))/2 ||
			slices.ContainsFunc(written(r), func(part string) bool { return !strings.Contains(strings.Join(written(old), ""), part) }) {
			t.Fatalf("call %d of %d bytes, %d of them there: it wrote %.300q, %q\nan older record gives %.300q, %q",
				i, r.Bytes, len(r.Text), written(r), reason(r), written(old), reason(old))
		}
	}
}
