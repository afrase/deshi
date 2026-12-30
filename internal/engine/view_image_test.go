package engine

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	pngcodec "image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/shell"
	"github.com/afrase/deshi/internal/view"
)

func lookAt(path string) fake.Call {
	return fake.Call{Tool: "view_image", Arguments: fmt.Sprintf(`{"path":%q}`, path)}
}

// A command can leave a picture for the next call. Its bytes, not a path
// to read again, are what the model sees even after the original is gone.
func TestViewImage(t *testing.T) {
	both(t, func(t *testing.T, over API) {
		t.Helper()
		b := newBakery(t, nil, fake.Reply{fake.Command{Command: `cp seed 'loaf 1'`}, lookAt("loaf 1")}, yes, yes)
		b.over(over)
		var pic bytes.Buffer
		b.must(pngcodec.Encode(&pic, image.NewGray(image.Rect(0, 0, 3, 2))))
		b.must(os.WriteFile(filepath.Join(b.folder, "seed"), pic.Bytes(), 0o600))
		c := b.create()
		c.asks("Look at the loaf")
		if !bytes.Contains(b.posts()[0].Body, []byte(`"name":"view_image"`)) || !strings.Contains(c.result("c2"), "shown below") {
			t.Fatalf("missing tool or image: %s", script(c.events()))
		}
		b.must(os.Remove(filepath.Join(b.folder, "loaf 1")))
		c.fork(0, "").asks("Look again")
		for _, post := range b.posts()[1:] {
			if !bytes.Contains(post.Body, []byte(base64.StdEncoding.EncodeToString(pic.Bytes()))) {
				t.Error("the request lost the picture")
			}
		}
		if list := view.Prunable(readLog(t, c.dir)); len(list) != 1 || list[0].Title != "view_image" || list[0].Images != 1 {
			t.Errorf("prunable: %+v", list)
		}
		account, err := c.Accounting(t.Context())
		b.must(err)
		if tools := account.Activity.Tools; len(tools) != 2 || tools[1].Kind != "view_image" || tools[1].ResultTokens < view.ImageTokens {
			t.Errorf("tools: %+v", tools)
		}
		events := c.closeAndCompare()
		find(t, events, func(e CommandStarted) bool {
			return e.Call == "c2" && e.Tool == "view_image" && e.Server == "" && e.PID == 0
		})
		find(t, events, func(r CommandResult) bool {
			return r.Call == "c2" && !r.Failed && len(r.Images) == 1 && r.Images[0].Type == "image/png"
		})
	})
}

func TestViewImageFormats(t *testing.T) {
	b := newBakery(t, nil)
	c := b.create()
	one := image.NewGray(image.Rect(0, 0, 1, 1))
	var jpg, frame bytes.Buffer
	b.must(jpeg.Encode(&jpg, one, nil))
	b.must(gif.Encode(&frame, one, nil))
	webp, err := base64.StdEncoding.DecodeString("UklGRh4AAABXRUJQVlA4TBEAAAAvAAAAAAdQoJI0qv+BiOh/AAA=") // 1x1 lossless
	b.must(err)
	for kind, data := range map[string][]byte{"image/jpeg": jpg.Bytes(), "image/gif": frame.Bytes(), "image/webp": webp} {
		b.must(os.WriteFile(filepath.Join(b.folder, "loaf"), data, 0o600))
		got, err := c.viewImage([]byte(`{"path":"loaf"}`))
		if err != nil || got.Type != kind || !bytes.Equal(got.Data, data) {
			t.Errorf("%s: got %q, %v", kind, got.Type, err)
		}
	}
}

func TestViewImageFit(t *testing.T) {
	b := newBakery(t, func(c *Config) {
		c.Fit = func(i Image) (Image, error) {
			if i.Type != "image/png" || !bytes.Equal(i.Data, png("big").Data) {
				return Image{}, errors.New("broken picture")
			}
			return png("small"), nil
		}
	})
	path := filepath.Join(t.TempDir(), "out.png")
	b.must(os.WriteFile(path, png("big").Data, 0o600))
	b.must(os.WriteFile(filepath.Join(b.folder, "bad"), png("broken").Data, 0o600))
	b.server.Add(fake.Reply{lookAt(path), lookAt("bad")}, yes)
	c := b.create()
	c.asks("Look")
	if !strings.Contains(string(b.last().Body), base64.StdEncoding.EncodeToString(png("small").Data)) || !strings.Contains(c.result("c2"), "broken picture") {
		t.Error(script(c.events()))
	}
	files, err := os.ReadDir(filepath.Join(c.dir, "img"))
	b.must(err)
	if len(files) != 1 {
		t.Error("only the fitted picture should be kept")
	}
}

func TestViewImageRejects(t *testing.T) {
	b := newBakery(t, nil)
	b.must(os.WriteFile(filepath.Join(b.folder, "text.png"), []byte("not a picture"), 0o600))
	b.must(os.WriteFile(filepath.Join(b.folder, "half"), png("broken").Data, 0o600))
	b.must(unix.Mkfifo(filepath.Join(b.folder, "pipe"), 0o600))
	big := filepath.Join(b.folder, "big")
	b.must(os.WriteFile(big, nil, 0o600))
	b.must(os.Truncate(big, maxImageSource+1))
	calls := fake.Reply{lookAt(""), lookAt("missing"), lookAt("."), lookAt("pipe"), lookAt("text.png"), lookAt("half"), lookAt("big"),
		fake.Call{Tool: "view_image", Arguments: `{"command":"touch ran"}`}}
	b.server.Add(calls, yes)
	c := b.create()
	c.asks("Try these")
	if count(c.events(), func(r CommandResult) bool { return r.Failed && len(r.Images) == 0 }) != len(calls) || !strings.Contains(c.result("c7"), "16 MiB") {
		t.Error(script(c.events()))
	}
	files, err := os.ReadDir(filepath.Join(c.dir, "img"))
	b.must(err)
	if len(files) != 0 || bytes.Contains(b.last().Body, []byte("not a picture")) {
		t.Error("a non-image was kept or sent")
	}
}

func TestViewImageOldChat(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{lookAt("loaf.png")}, yes)
	c := b.create()
	b.must(c.Close(t.Context()))
	path := filepath.Join(c.dir, "log.jsonl")
	data, err := os.ReadFile(path)
	b.must(err)
	first, rest, _ := strings.Cut(string(data), "\n")
	old, _, _ := strings.Cut(first, `,{"name":"view_image"`)
	old = strings.Replace(old, fmt.Sprintf(`"v":%d`, log.Version), `"v":2`, 1)
	b.must(os.WriteFile(path, []byte(old+"]}\n"+rest), 0o600))
	s, err := b.Open(t.Context(), c.id)
	b.must(err)
	c = b.watch(s)
	c.asks("Look")
	if bytes.Contains(b.posts()[0].Body, []byte("view_image")) || !strings.Contains(c.result("c1"), "there is no tool") {
		t.Error(script(c.events()))
	}
	if got, err := c.fork(0, "").Capabilities(t.Context(), 0); err != nil || !slices.Equal(got.Native, []string{"bash", "mcp"}) {
		t.Errorf("fork tools: %v, %v", got.Native, err)
	}
}

func TestViewImageInterrupted(t *testing.T) {
	b := newBakery(t, nil)
	call := log.Call{Call: "c1", Tool: log.ViewImage, Input: []byte(`{"path":"roll"}`)}
	c := b.written(log.Turn{Turn: 1}, log.Input{Text: "Look"}, log.Request{For: log.ForTurn},
		log.Reply{Stop: log.StopToolUse, Calls: []log.Call{call}}, log.Command{Call: "c1", Tool: log.ViewImage})
	find(t, c.history(), func(r CommandResult) bool { return r.How == log.HowUnknown && r.Text == shell.CutOff })
}
