package deshi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// Prompt is a message to the model.
type Prompt struct {
	ID     string // the host's own; it comes back in Input
	Text   string
	Images []Image
	Notes  []Note // what the host adds, kept apart from the user's words
	Cause  string // "" is the user; any other word comes back in TurnStarted
}

// Image is a picture: PNG, JPEG, GIF or WebP. One with a long edge over
// 2,000 pixels or with more than 5 MB in base64 may be refused by the server,
// and then with every later message too.
type Image struct {
	Type string // its media type, as "image/png"
	Data []byte
}

// Note is a fact for the model that the user didn't write. The model gets it
// as <note kind="..." name="value">text</note>.
type Note struct {
	Kind  string
	Attrs [][2]string // names and values
	Text  string
}

// systemText is what a new chat tells the model first. Each chat keeps the
// text it began with.
func systemText(folder string, now time.Time) string {
	system := runtime.GOOS
	switch system {
	case "darwin":
		system = "macOS"
	case "linux":
		system = "Linux"
	}
	return fmt.Sprintf(`You are a coding agent working with a user in %s, on %s (%s). This chat began on %s.

You work in a simple loop: the tools you call run, their results come back, and you go on. How you get there is yours to choose. Be thorough and efficient, and give the task your best. Do all that was asked and nothing beyond it. Find out what the files or a command can tell you, and ask only what the user alone can decide.

# While you work
The user is watching. Before your first tool call, say in one sentence what you are about to do. After that, write a sentence when you find something, change direction, get stuck or start something slow. Put it in the same reply as your next tool call, since a reply without one ends your turn. One update can cover several steps. Leave out what the user can already see, and never report progress you haven't made.

# When you finish
Go on until the work is done. Before you say that a change works, run something that shows it. If you couldn't, say so. End with the result, not with a plan to go on: what you did, where it is, and what you found. The user may not have seen what your tools printed. Your replies are shown as Markdown. Write in the user's language.

# Notes
Text in <note> tags was added by the program that runs you, not typed by the user.`,
		folder, system, runtime.GOARCH, now.Format(time.DateOnly))
}

// tools are those of a new chat. Each chat keeps the ones it began with.
func tools() []log.Tool {
	return []log.Tool{{
		Name: log.Bash,
		Description: "Runs a command with bash in the chat's folder and returns stdout, stderr and the exit code. " +
			"Every call is a new shell with no input and no terminal. " +
			"After `wait` seconds the command goes on in the background and you get a note when it ends. " +
			"Start servers this way with a short wait, not with &.",
		Schema: json.RawMessage(`{"type":"object",` +
			`"properties":{"command":{"type":"string"},"wait":{"type":"integer","description":"Seconds. Default 120."}},` +
			`"required":["command"],"additionalProperties":false}`),
	}, {
		Name: mcp,
		Description: "Uses the tool servers that the servers notes name. " +
			"With `server` alone it lists that server's tools. " +
			"With `tool` too it explains that tool and its arguments. " +
			"With `arguments` too it calls the tool.",
		Schema: json.RawMessage(`{"type":"object",` +
			`"properties":{"server":{"type":"string"},"tool":{"type":"string"},` +
			`"arguments":{"type":"object","description":"The tool's own arguments; {} if it takes none."}},` +
			`"required":["server"],"additionalProperties":false}`),
	}}
}

// share is how much of the model's window one thing may fill, in bytes: a
// quarter, with three bytes to a token.
func share(window int64) int {
	if window == 0 {
		return 64 << 10
	}
	return int(window / 4 * 3)
}

// input puts a prompt in the log's form. Its images are on the disk then.
func (p Prompt) input(dir string) (log.Input, error) {
	in := log.Input{ID: p.ID, Text: p.Text}
	if strings.TrimSpace(p.Text) == "" && len(p.Images) == 0 && len(p.Notes) == 0 {
		return in, errors.New("the message is empty")
	}
	for _, n := range p.Notes {
		in.Notes = append(in.Notes, view.Note(n.Kind, n.Attrs, n.Text))
	}
	for _, i := range p.Images {
		image, err := i.save(dir)
		if err != nil {
			return in, err
		}
		in.Images = append(in.Images, image)
	}
	return in, nil
}

// extensions are of the types of image that the APIs take.
var extensions = map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp"}

// save keeps an image for the model.
func (i Image) save(dir string) (log.Image, error) {
	extension, ok := extensions[i.Type]
	if !ok {
		return log.Image{}, fmt.Errorf("an image can't be of the type %q", i.Type)
	}
	name, err := keepImage(dir, i.Data, extension)
	if err != nil {
		return log.Image{}, err
	}
	return log.Image{File: name, Type: i.Type, Bytes: int64(len(i.Data))}, nil
}

// keepImage writes an image to the chat's folder, under a name made of its
// content.
func keepImage(dir string, data []byte, extension string) (name string, err error) {
	if len(data) == 0 {
		return "", errors.New("an image is empty")
	}
	sum := sha256.Sum256(data)
	name = filepath.Join("img", hex.EncodeToString(sum[:16])+extension)
	// A crash may have left half a file under a name, so it is only given to
	// a whole one.
	f, err := os.CreateTemp(filepath.Join(dir, "img"), "new-*") // 0600
	if err != nil {
		return "", fmt.Errorf("an image could not be kept: %w", err)
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err == nil {
		err = os.Rename(f.Name(), filepath.Join(dir, name))
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", fmt.Errorf("an image could not be kept: %w", err)
	}
	return name, nil
}
