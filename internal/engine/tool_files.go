package engine

import (
	"errors"
	"fmt"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strings"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/notes"
	"github.com/afrase/deshi/internal/view"
)

// maxShots is how many pictures of one call the model gets.
const maxShots = 8

var errNoPicture = errors.New("it is no PNG, JPEG, GIF or WebP")

// shot is a picture that a tool gave, or another file.
type shot struct {
	Image

	kind string // what the tool says that it is, if that is no picture; else ""
	uri  string // what a server calls it, "" if it doesn't
	why  string // the model gets only its name, and why; "" if it gets the picture
}

// place is the line for the model on where a file is, which goes on with more.
func (s shot) place(file, more string) string {
	what, about := "image", ""
	if s.kind != "" {
		what, about, more = "file", ", "+s.kind, ""
	}
	if s.uri != "" {
		about += ", " + s.uri
	}
	return fmt.Sprintf("[%s: %q%s%s]", what, view.Shown(file), about, more)
}

var extensionForm = regexp.MustCompile(`^\.[a-z0-9]{1,8}$`)

// extension is for the name of its file. Without one a program that opens it may
// not know what it is.
func (s shot) extension() string {
	if known := extensions[s.Type]; known != "" {
		return known
	}
	name, _, _ := strings.Cut(s.uri, "?")
	_, subtype, _ := strings.Cut(s.kind, "/")
	if subtype == "plain" {
		subtype = "txt"
	}
	for _, extension := range []string{strings.ToLower(path.Ext(name)), "." + subtype} {
		if extensionForm.MatchString(extension) {
			return extension
		}
	}
	return ""
}

// kindOf gives the media type that a tool has said if it is that of no picture.
func kindOf(said string) string {
	kind, _, err := mime.ParseMediaType(said) // it can't have a line break or a space in it
	if err != nil || strings.HasPrefix(kind, "image/") || len(kind) > maxNamed {
		return ""
	}
	return kind
}

// maxNamed is what the model gets of a file's type or name at a server, in bytes.
const maxNamed = 200

// sized makes the pictures of a call ready to be sent. What a picture is only
// its bytes say, never the server. The caller recovers from a panic, but one of
// the host over a picture is no reason to lose what the tool said. uris are those
// of the images, if there are any.
func (s *Session) sized(images []Image, uris []string) []shot {
	fit := s.h.config.Fit
	shots := make([]shot, len(images))
	sent := 0
	for i, image := range images {
		said := image.Type
		image.Type = http.DetectContentType(image.Data)
		shots[i].Image = image
		if i < len(uris) {
			shots[i].uri = notes.Start(notes.OneLine(uris[i]), maxNamed)
		}
		switch {
		case extensions[image.Type] == "":
			if said == "" && shots[i].uri != "" { // it is one of a server, which need not say
				said = image.Type
			}
			shots[i].kind, shots[i].why = kindOf(said), errNoPicture.Error()
			continue
		case sent == maxShots:
			shots[i].why = fmt.Sprintf("a call shows %d at most", maxShots)
			continue
		case fit != nil:
			fitting, err := Image{}, errFault
			s.protect(func() { fitting, err = fit(image) })
			fitting.Type = http.DetectContentType(fitting.Data)
			if err == nil && extensions[fitting.Type] == "" {
				err = errNoPicture
			}
			if err != nil {
				shots[i].why = wordsOf(err)
				continue
			}
			shots[i].Image = fitting
		}
		sent++
	}
	return shots
}

// notKept is the line for the model in place of an image or a file.
func notKept(file bool) string {
	if file {
		return "[a file could not be kept]"
	}
	return "[an image could not be kept]"
}

// develop keeps the pictures of a call in the chat's folder and adds them to its
// result. It gives a line on each for the text.
func (s *Session) develop(shots []shot, r *log.Result) string {
	var lines []string
	for _, shot := range shots {
		file, err := keepImage(s.dir, shot.Data, shot.extension())
		switch {
		case err != nil:
			s.h.config.Log.Warn("a picture of a call could not be kept", "chat", s.id, "call", r.Call, "error", err)
			r.Missed = append(r.Missed, log.Missed{File: shot.kind != ""})
			lines = append(lines, notKept(shot.kind != ""))
		case shot.why != "":
			r.Named = append(r.Named, file)
			if shot.kind == "" {
				r.Missed = append(r.Missed, log.Missed{Why: shot.why})
			}
			lines = append(lines, shot.place(file, ", not shown: "+shot.why))
		default:
			r.Images = append(r.Images, log.Image{File: file, Type: shot.Type, Bytes: int64(len(shot.Data))})
			lines = append(lines, shot.place(file, ", shown below"))
		}
	}
	return strings.Join(lines, "\n")
}
