package deshi

import (
	"cmp"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// A tool may give pictures that the server doesn't take: the model may know
// none, or a file may be no real picture. Nobody can take them back, as they
// can a message of their own, so a chat that sent them again each time would be
// stuck. They are left out of an attempt like a field.

// simpler leaves something out after a failure that may be about more than the
// size: pictures that no reply has seen, or a field.
//
// The pictures go first. They are what is new, so the server took all else
// before, except thinking that comes back to it for the first time. No
// reasoning goes with them, and if that was wrong they come back. Only a
// failure that names a field and no image leaves them in.
func (a *attempt) simpler(records []log.Record, half *log.Shrink, failure *log.Error, bytes int64) bool {
	a.culprit = "" // the last guess has not helped
	p := a.proven(records, half)
	return a.withoutPictures(a.pictures(records, half), p, failure, bytes) || a.less(p, failure, bytes)
}

// pictures gives those that no reply has seen and that would be sent again.
func (a *attempt) pictures(records []log.Record, half *log.Shrink) []log.Drop {
	if a.begun {
		return nil
	}
	return view.Unseen(with(records, a.leftOut(half)...))
}

// withoutPictures takes them out. If the failure doesn't speak of images that
// is a guess: when the server refuses the request without them too, they come
// back. It is made only once, and once more when the thinking had to go.
func (a *attempt) withoutPictures(pictures []log.Drop, p view.Proof, failure *log.Error, bytes int64) bool {
	image := a.says(failure, "image")
	thinking, effort := a.named(p, failure)
	switch {
	case a.unseen != nil:
		if a.unsure && !image {
			a.unseen, a.tried = nil, true
		}
		a.unsure = false
		return false
	case len(pictures) == 0 || !image && (thinking || effort || a.tried):
		return false
	default:
		a.unseen, a.unsure = &log.Shrink{New: true, Why: why(failure), Drop: pictures, Before: bytes}, !image
		return true
	}
}

// leftOut gives what the next request is made with beside the log: another API,
// and the shrinks. Half of the chat is without the thinking too.
func (a *attempt) leftOut(half *log.Shrink) []log.Body {
	out := a.moved()
	for _, s := range []*log.Shrink{a.unseen, cmp.Or(half, a.forget)} {
		if s != nil {
			out = append(out, *s)
		}
	}
	return out
}
