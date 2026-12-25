package view

import (
	"fmt"

	"github.com/afrase/deshi/internal/log"
)

// Unseen gives what to take out of a chat to be without the images of results
// that no reply has seen yet.
func Unseen(records []log.Record) []log.Drop {
	path := sent(records)
	dropped, _, _ := drops(path)
	var unseen []log.Drop
	for _, r := range path {
		switch b := r.Body.(type) {
		case log.Reply:
			if !b.Cut || b.Text != "" { // else the server may not have taken them
				unseen = nil
			}
		case log.Result:
			for i, image := range b.Images {
				if _, gone := dropped[place{r.N, i}]; !gone {
					text := fmt.Sprintf(`[the server did not take this image. It is in %q]`, Shown(image.File))
					unseen = append(unseen, log.Drop{N: r.N, Image: &i, Text: text})
				}
			}
		default:
		}
	}
	return unseen
}
