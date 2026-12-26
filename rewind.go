package deshi

import (
	"context"
	"os"
	"path/filepath"
	"slices"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// Rewind goes back to an earlier point of the chat. at is the N of an event
// that History gives:
//
//   - An Input: to just before that message. Rewind returns its text, images
//     and ID, and in Slash the skill that it named, so that it can be written anew.
//   - A RequestStarted, Reply, CommandStarted, CommandResult or CommandEnded: to
//     just after the reply with all its commands.
//   - A Rewound: to just before that one, which undoes it.
//
// Anything else is ErrPoint, and so is a point that is no longer in the chat.
// While a turn runs the error is ErrRunning, and a *BusyError while another
// program works in the chat.
//
// Nothing is deleted, no file is changed back and no command is stopped. The
// model is told with the next message if commands ran in the part that is
// gone. Until then nothing starts by itself.
func (s *Session) Rewind(ctx context.Context, at int64) (Prompt, error) {
	var before Prompt
	err := s.ask(ctx, func() error {
		if s.turn != nil {
			return ErrRunning
		}
		if err := s.load(); err != nil {
			return err
		}
		defer s.unload()
		p, err := pointOf(s.records, at)
		if err != nil {
			return err
		}
		if err := s.add(log.Rewind{To: p.to, Undo: p.undo}); err != nil {
			return err
		}
		before = s.prompt(p.input)
		return nil
	})
	return before, err
}

// prompt gives a message as it was sent. A rewind must work whatever became of
// the files, so an image that can't be read is left out.
func (s *Session) prompt(in log.Input) Prompt {
	p := Prompt{ID: in.ID, Text: in.Text}
	if in.Skill != nil {
		p.Slash = "/" + in.Skill.Name
	}
	for _, i := range in.Images {
		data, err := os.ReadFile(filepath.Join(s.dir, i.File))
		if err != nil {
			s.h.config.Log.Warn("an image of a message that was taken back is gone", "chat", s.id, "error", err)
			continue
		}
		p.Images = append(p.Images, Image{Type: i.Type, Data: data})
	}
	return p
}

// point is a place in a chat to go back to.
type point struct {
	to    int64     // the last record that stays
	undo  bool      // it takes back the rewind at to+1
	input log.Input // the message at to+1, if it is before one
}

// pointOf gives the point that the event at stands for, or ErrPoint.
func pointOf(records []log.Record, at int64) (point, error) {
	if at < 1 || at > int64(len(records)) {
		return point{}, ErrPoint
	}
	path := view.Path(records)
	counts := slices.ContainsFunc(path, func(r log.Record) bool { return r.N == at })
	ran := func(call string) (point, error) {
		return stepOf(path, func(_ int64, r log.Reply) bool {
			return slices.ContainsFunc(r.Calls, func(c log.Call) bool { return c.Call == call })
		})
	}
	switch b := records[at-1].Body.(type) {
	case log.Input:
		if !counts {
			return point{}, ErrPoint
		}
		p := point{to: at - 1, input: b}
		if _, ok := records[p.to-1].Body.(log.Turn); ok {
			p.to-- // the turn began with it
		}
		return p, nil
	case log.Rewind:
		if !counts {
			return point{}, ErrPoint
		}
		return point{to: at - 1, undo: true}, nil
	case log.Request:
		return stepOf(path, func(_ int64, r log.Reply) bool { return r.Request == at })
	case log.Reply:
		return stepOf(path, func(n int64, _ log.Reply) bool { return n == at })
	case log.Command:
		return ran(b.Call)
	case log.Result:
		return ran(b.Call)
	case log.Ended: // it may be shown although the rewind before it cut it
		return ran(b.Call)
	default:
		return point{}, ErrPoint
	}
}

// stepOf gives the point after a reply on the path and the results of all its
// calls.
func stepOf(path []log.Record, is func(n int64, r log.Reply) bool) (point, error) {
	var p point
	waits := map[string]bool{}
	for _, r := range path {
		switch b := r.Body.(type) {
		case log.Reply:
			if p.to == 0 && is(r.N, b) {
				p.to = r.N
				for _, c := range b.Calls {
					waits[c.Call] = true
				}
			}
		case log.Result:
			if waits[b.Call] {
				delete(waits, b.Call)
				p.to = r.N
			}
		default:
		}
	}
	if p.to == 0 || len(waits) > 0 {
		return point{}, ErrPoint
	}
	return p, nil
}
