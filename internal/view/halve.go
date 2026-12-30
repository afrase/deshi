package view

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/afrase/deshi/internal/log"
)

// Shown is a file of the chat as the model is told of it. Each command has
// the variable, and it stays right in a copy of the chat.
func Shown(file string) string { return "$DESHI_CHAT/" + file }

// Halve gives what to take out of a chat that the server refused: the oldest
// images until at most half of their bytes are left, and the same of the
// calls' outputs. With noImages the server has refused images as such, so all of
// them go. Those of the newest message stay in any case, as the user can take
// that one back.
//
// ok says whether the request would be another one then. It may be that also
// with nothing to take out, since a shrink leaves out the reasoning before it.
func Halve(records []log.Record, noImages bool) (drop []log.Drop, ok bool) {
	path, by := sent(records), pickedBy(records)
	dropped, shrunk, _ := drops(path)
	newest := newestMessage(path)
	files := map[string]string{} // the output file of each call
	var images, outputs []weight
	for _, r := range path {
		switch b := r.Body.(type) {
		case log.Compact:
			if r.N != newest {
				images = append(images, weigh(r.N, b.Images, dropped)...)
			}
		case log.Input:
			if r.N != newest {
				images = append(images, weigh(r.N, b.Images, dropped)...)
			}
		case log.Reply:
			ok = ok || r.N > shrunk && b.By == by && len(b.Raw) > 0
		case log.Command:
			files[b.Call] = b.Out
		case log.Result:
			images = append(images, weigh(r.N, b.Images, dropped)...)
			file := cmp.Or(files[b.Call], b.Out)
			text := outputTaken(file, b.Text)
			if job := b.Job(); job != "" { // the path is in the block
				text = "[this output was taken out to save room]\n" + job
			}
			_, gone := dropped[place{r.N, -1}]
			if gain := int64(len(b.Text) - len(text)); file != "" && !gone && gain > 0 {
				outputs = append(outputs, weight{log.Drop{N: r.N, Text: text}, gain})
			}
		default:
		}
	}
	if noImages {
		for _, w := range images {
			drop = append(drop, w.drop)
		}
	} else {
		drop = half(images)
	}
	drop = append(drop, half(outputs)...)
	return drop, ok || len(drop) > 0
}

// newestMessage is the last record in which the user said something.
func newestMessage(path []log.Record) int64 {
	for _, r := range slices.Backward(path) {
		switch b := r.Body.(type) {
		case log.Compact:
			return r.N
		case log.Input:
			if !blank(b.Text) || len(b.Images) > 0 {
				return r.N
			}
		default:
		}
	}
	return 0
}

// weight is something that can be taken out, and the bytes that saves.
type weight struct {
	drop log.Drop
	gain int64
}

func weigh(n int64, images []log.Image, dropped map[place]string) []weight {
	var all []weight
	for i, image := range images {
		if _, gone := dropped[place{n, i}]; !gone {
			text := fmt.Sprintf(`[an image was taken out to save room. It is in %q]`, Shown(image.File))
			all = append(all, weight{log.Drop{N: n, Image: &i, Text: text}, image.Bytes})
		}
	}
	return all
}

// outputTaken stands for an output. The last line, which says how the call
// went, stays.
func outputTaken(file, text string) string {
	last := text[strings.LastIndexByte(text, '\n')+1:]
	return fmt.Sprintf("[this output was taken out to save room. All of it is in %q]\n%s", Shown(file), last)
}

// half takes from the front until at most half of all is left.
func half(all []weight) []log.Drop {
	var total int64
	for _, w := range all {
		total += w.gain
	}
	var drop []log.Drop
	for left := total; left > total/2; {
		w := all[len(drop)]
		drop = append(drop, w.drop)
		left -= w.gain
	}
	return drop
}
