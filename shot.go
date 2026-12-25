package deshi

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// maxShots is how many pictures of one call the model gets.
const maxShots = 8

var errNoPicture = errors.New("it is no PNG, JPEG, GIF or WebP")

// shot is a picture that a tool gave.
type shot struct {
	Image

	why string // the model gets only its name, and why; "" if it gets the picture
}

// sized makes the pictures of a call ready to be sent. What a picture is only
// its bytes say, never the server. The caller recovers from a panic, but one of
// the host over a picture is no reason to lose what the tool said.
func (s *Session) sized(images []Image) []shot {
	fit := s.h.config.Fit
	shots := make([]shot, len(images))
	sent := 0
	for i, image := range images {
		image.Type = http.DetectContentType(image.Data)
		shots[i].Image = image
		switch {
		case extensions[image.Type] == "":
			shots[i].why = errNoPicture.Error()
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

// develop keeps the pictures of a call in the chat's folder and adds them to its
// result. It gives a line on each for the text.
func (s *Session) develop(shots []shot, r *log.Result) string {
	var lines []string
	for _, shot := range shots {
		file, err := keepImage(s.dir, shot.Data, extensions[shot.Type])
		switch {
		case err != nil:
			s.h.config.Log.Warn("a picture of a call could not be kept", "chat", s.id, "call", r.Call, "error", err)
			lines = append(lines, "[an image could not be kept]")
		case shot.why != "":
			r.Named = append(r.Named, file)
			lines = append(lines, fmt.Sprintf("[image: %q, not shown: %s]", view.Shown(file), shot.why))
		default:
			r.Images = append(r.Images, log.Image{File: file, Type: shot.Type, Bytes: int64(len(shot.Data))})
			lines = append(lines, fmt.Sprintf("[image: %q, shown below]", view.Shown(file)))
		}
	}
	return strings.Join(lines, "\n")
}
