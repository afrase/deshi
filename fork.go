package deshi

import (
	"cmp"
	"context"
	"errors"
	"os"
	"slices"

	"github.com/afrase/deshi/internal/log"
)

// Fork makes a second chat that has everything up to a point of this one, and
// opens it. at is an event as for Rewind. 0 is all that has finished: while a
// turn runs, all before that turn. folder is where the commands of the new
// chat run, an absolute path; "" is the same as here.
//
// This chat is only read, so it may be in the middle of a turn, or in use by
// another program. Its commands stay its own: the new chat doesn't list, stop
// or wait for them. From the time of the fork on, the chats have nothing in
// common, and either can be deleted. The new one has the model that is picked
// here now.
//
// Its events begin with a Started that says where it comes from. All up to
// Started.At is copied, and what was open there is over.
func (s *Session) Fork(ctx context.Context, at int64, folder string) (*Session, error) {
	if folder == "" {
		folder = s.first.Folder
	} else {
		var err error
		if folder, err = checkFolder(folder); err != nil {
			return nil, err
		}
	}
	records, err := s.recorded(ctx)
	if err != nil {
		return nil, err
	}
	to := int64(len(finished(records)))
	if at != 0 {
		p, err := pointOf(records, at)
		if err != nil {
			return nil, err
		}
		to = p.to
	}
	first := log.Session{
		Folder: folder, System: s.first.System, Tool: s.first.Tool, Tools: s.first.Tools,
		From: &log.From{
			ID: s.id, At: to,
			Commands: knownOn(records[:to]).leftOut || slices.ContainsFunc(records[to:], isCommand),
		},
		First: cmp.Or(s.first.First, &log.First{ID: s.id, Folder: s.first.Folder}),
	}
	var more []log.Body
	if o, ok := lastOptions(records); ok {
		o.Refused = "" // no news there
		more = append(more, o)
	}
	dir, err := log.Fork(ctx, s.dir, to, first, more...)
	if err != nil {
		return nil, err
	}
	fork, _, err := s.h.reopen(dir)
	if errors.Is(err, ErrClosed) { // nobody would know of it
		err = errors.Join(err, os.RemoveAll(dir))
	}
	return fork, err
}

// finished gives a log without the turn that runs, if one does. In a fork the
// turns that were copied are over.
func finished(records []log.Record) []log.Record {
	var copied int64
	if s, ok := records[0].Body.(log.Session); ok && s.From != nil {
		copied = s.From.At
	}
	for i, r := range slices.Backward(records) {
		if r.N <= copied {
			break
		}
		switch r.Body.(type) {
		case log.End, log.Rewind:
			return records
		case log.Turn:
			return records[:i]
		default:
		}
	}
	return records
}
