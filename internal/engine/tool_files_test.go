package engine

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
)

// png is no whole picture, but begins like one.
func png(rest string) Image {
	return Image{Type: "text/html", Data: []byte("\x89PNG\r\n\x1a\n" + rest)}
}

var hash = regexp.MustCompile(`img/[0-9a-f]{32}`)

// photographed is a chat whose one call gave these pictures, and its result.
func (b *bakery) photographed(text string, images ...Image) (*chat, log.Result) {
	b.t.Helper()
	b.server.Add(fake.Reply{fake.Thinking("Hm"), uses(`{"server":"oven","tool":"clean","arguments":{}}`)}, fake.Reply{fake.Text("Yes.")})
	c := b.create()
	c.Serve(newOven(func(context.Context, string) (ToolResult, error) { return ToolResult{Text: text, Images: images}, nil }))
	c.asks("Look")
	var result log.Result
	for _, r := range readLog(b.t, c.dir) {
		if found, ok := r.Body.(log.Result); ok {
			result = found
		}
	}
	return c, result
}

// Pictures go to the model behind the results, as what their bytes are. What
// can't be sent is only named, and all of them are in the chat's folder.
func TestPicturesOfACall(t *testing.T) { both(t, testPicturesOfACall) }

func testPicturesOfACall(t *testing.T, over API) {
	small := func(i Image) (Image, error) {
		switch {
		case bytes.Contains(i.Data, []byte("half")):
			return i, errors.New("it is broken")
		case bytes.Contains(i.Data, []byte("panic")):
			panic("crumbs")
		case bytes.Contains(i.Data, []byte("odd")):
			return Image{Type: "image/png", Data: []byte("text")}, nil
		}
		return png("small"), nil
	}
	const shown, line = `[image: "$DESHI_CHAT/img/H.png", shown below]`, "\n[done in T s]"
	notShown := func(why string) string { return `[image: "$DESHI_CHAT/img/H.png", not shown: ` + why + "]" }
	for name, c := range map[string]struct {
		fit    func(Image) (Image, error)
		images []Image
		want   string
		sent   []string // the start of each picture that the model gets
	}{
		"as it is":       {nil, []Image{png("loaf")}, shown + line, []string{"loaf"}},
		"made fit":       {small, []Image{png("loaf"), png("loaf")}, shown + "\n" + shown + line, []string{"small", "small"}},
		"half a file":    {small, []Image{png("half"), png("loaf")}, notShown("it is broken") + "\n" + shown + line, []string{"small"}},
		"a panic":        {small, []Image{png("panic")}, notShown("a fault in the program: its own log says more") + line, nil},
		"made something": {small, []Image{png("odd")}, notShown("it is no PNG, JPEG, GIF or WebP") + line, nil},
		"no picture":     {small, []Image{{Type: "image/png", Data: []byte("text")}}, `[image: "$DESHI_CHAT/img/H", not shown: it is no PNG, JPEG, GIF or WebP]` + line, nil},
		"other files": {
			nil, []Image{{Type: "application/pdf", Data: []byte("%PDF")}, {Type: "Text/CSV; charset=utf-8", Data: []byte("a,b")}, {Type: "bread\n]", Data: []byte("rye")}},
			`[file: "$DESHI_CHAT/img/H.pdf", application/pdf]` + "\n" + `[file: "$DESHI_CHAT/img/H.csv", text/csv]` + "\n" +
				`[image: "$DESHI_CHAT/img/H", not shown: it is no PNG, JPEG, GIF or WebP]` + line, nil,
		},
		"empty": {nil, []Image{{Type: "image/png"}}, "[an image could not be kept]" + line, nil},
		"too many": {
			nil, append(slices.Repeat([]Image{png("loaf")}, 8), png("bun"), Image{Data: []byte("text")}),
			strings.Repeat(shown+"\n", 8) + notShown("a call shows 8 at most") + "\n" + `[image: "$DESHI_CHAT/img/H", not shown: it is no PNG, JPEG, GIF or WebP]` + line,
			slices.Repeat([]string{"loaf"}, 8),
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, func(config *Config) { config.Fit = c.fit })
			b.over(over)
			for _, text := range []string{"Seen.", ""} {
				chat, r := b.photographed(text, c.images...)
				want := c.want
				if text != "" {
					want = text + "\n" + want
				}
				if got := took.ReplaceAllString(hash.ReplaceAllString(r.Text, "img/H"), "T s"); got != want {
					t.Errorf("got\n%s\nwant\n%s", got, want)
				}
				if len(r.Images) != len(c.sent) || len(r.Images)+len(r.Named) != len(c.images) && name != "empty" {
					t.Errorf("sent are %+v, and named %q", r.Images, r.Named)
				}
				for i, image := range r.Images {
					data, err := os.ReadFile(filepath.Join(chat.dir, image.File))
					if err != nil || !bytes.HasPrefix(data[8:], []byte(c.sent[i])) || image.Type != "image/png" || image.Bytes != int64(len(data)) {
						t.Errorf("%+v is %q, %v", image, data, err)
					}
					if last := string(b.last().Body); !strings.Contains(last, base64.StdEncoding.EncodeToString(data)) {
						t.Errorf("it is not in %s", last)
					}
				}
				// When the text is taken out to save room, this is where it says all of it is.
				all, err := os.ReadFile(filepath.Join(chat.dir, "out", "c1.txt"))
				if below, _, _ := strings.Cut(r.Text, "\n[done in"); err != nil || string(all) != below {
					t.Errorf("the output file has\n%s\n%v", all, err)
				}
				fork := chat.fork(0, "")
				for _, file := range r.Named {
					if _, err := os.Stat(filepath.Join(fork.dir, file)); err != nil {
						t.Errorf("the fork lacks a file that was named: %v", err)
					}
				}
			}
		})
	}
}

// A model that takes no pictures is asked once more without those of each call,
// and keeps its reasoning.
func TestAModelWithoutPictures(t *testing.T) { both(t, testAModelWithoutPictures) }

func testAModelWithoutPictures(t *testing.T, over API) {
	look := uses(`{"server":"oven","tool":"clean","arguments":{}}`)
	image := badRequest("This model takes no image input")
	b := newBakery(t, nil, fake.Reply{fake.Thinking("Hm"), look}, image, fake.Reply{fake.Thinking("So"), look}, image, fake.Reply{fake.Text("Clean.")}, fake.Reply{fake.Text("Yes.")})
	b.over(over)
	c := b.create()
	c.Serve(newOven(func(context.Context, string) (ToolResult, error) {
		return ToolResult{Text: "Seen.", Images: []Image{png("loaf"), png("bun")}}, nil
	}))
	c.asks("Look twice")
	c.asks("And now?")
	if got, want := looks(b.posts()), "0 2T 0T 2T 0T 0T"; got != want {
		t.Errorf("the requests had %s, not %s", got, want)
	}
	if n := count(c.events(), func(s Shrunk) bool { return s.New && s.Images == 2 }); n != 2 {
		t.Errorf("pictures were left out %d times", n)
	}
	b.checkPrefixesBut(3, 5)
}

// A chat with pictures that a model has seen moves to one that takes none.
func TestMovingToAModelWithoutPictures(t *testing.T) {
	image, yes := badRequest("This model takes no image input"), fake.Reply{fake.Text("Yes.")}
	for name, c := range map[string]struct {
		do    func(*chat)
		steps []fake.Step
		want  string
	}{
		"a message": {func(c *chat) { c.asks("And now?") }, []fake.Step{image, yes, yes}, "4 0 0"},
		"a summary": {func(c *chat) { c.compact("", false); c.ends(3) }, []fake.Step{image, yes, yes}, "4 0 0"},
		"a question": {
			func(c *chat) {
				_, err := c.Ask(t.Context(), "Well?")
				c.b.must(err)
			},
			[]fake.Step{image, yes, image, yes}, "4 0 4 0", // nothing is written down
		},
		"with a picture": {
			func(c *chat) {
				c.b.must(c.Send(t.Context(), Prompt{Text: "And this?", Images: []Image{{Type: "image/png", Data: []byte("bun")}}}))
				if end := c.ends(3); end.How != "failed" {
					t.Errorf("it ended as %+v", end)
				}
			},
			[]fake.Step{image, image, image, yes}, "5 1 5 0",
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, yes)
			first := b.create()
			b.must(first.Send(t.Context(), Prompt{Text: "Look", Images: []Image{{Type: "image/png", Data: []byte("loaf")}}}))
			first.ends(1)
			first.Serve(newOven(func(context.Context, string) (ToolResult, error) {
				return ToolResult{Images: []Image{png("a"), png("b"), png("c")}}, nil
			}))
			b.server.Add(fake.Reply{fake.Thinking("Hm"), uses(`{"server":"oven","tool":"clean","arguments":{}}`)}, yes)
			first.asks("Look there too")
			before := len(b.posts())
			b.must(first.SetOptions(t.Context(), Options{Connection: "work", Model: "gardener-1"}))
			b.server.Add(c.steps...)
			c.do(first)
			first.asks("Go on")
			if got := looks(b.posts()[before:]); got != c.want {
				t.Errorf("the requests had %s, not %s", got, c.want)
			}
			first.closeAndCompare()
		})
	}
}

// A file of a server keeps the name that it has there.
func TestTheNameOfAFile(t *testing.T) {
	pdf := []byte("%PDF-1.7")
	for _, c := range []struct {
		image     Image
		uri, want string
	}{
		{Image{Type: "application/pdf", Data: pdf}, "garden://plan.pdf", `[file: "$DESHI_CHAT/F.pdf", application/pdf, garden://plan.pdf]`},
		{Image{Type: "application/vnd.garden.plan", Data: pdf}, "garden://beds/Plan.XLSX?v=1.2", `[file: "$DESHI_CHAT/F.xlsx", application/vnd.garden.plan, garden://beds/Plan.XLSX?v=1.2]`},
		{Image{Data: pdf}, "garden://plan/../../a.b/c", `[file: "$DESHI_CHAT/F.pdf", application/pdf, garden://plan/../../a.b/c]`},
		{Image{Type: "application/octet-stream", Data: pdf}, "a.\n]b", `[file: "$DESHI_CHAT/F", application/octet-stream, a. ]b]`},
		{Image{Data: []byte("rye")}, "garden://notes", `[file: "$DESHI_CHAT/F.txt", text/plain, garden://notes]`},
		{png("loaf"), "garden://loaf", `[image: "$DESHI_CHAT/F.png", garden://loaf, shown below]`},
	} {
		s := newBakery(t, nil).create()
		shots := s.sized([]Image{c.image}, []string{c.uri})
		if got := shots[0].place("F"+shots[0].extension(), ", shown below"); got != c.want {
			t.Errorf("got %s, want %s", got, c.want)
		}
	}
	if long := (&Session{h: &Harness{}}).sized([]Image{{Data: pdf}}, []string{strings.Repeat("a", 1000)}); len(long[0].uri) > maxNamed {
		t.Errorf("it has %d bytes", len(long[0].uri))
	}
}
