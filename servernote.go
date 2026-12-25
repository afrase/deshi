package deshi

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// What the note on the servers may take, in bytes. A server whose lines take
// more than maxWhole has only the names of its tools there.
const (
	maxWhole = 8 << 10
	maxNote  = 16 << 10
)

const serversText = "For the tool mcp. An argument with ? may be left out, and one without a type is a string. " +
	"Where only names stand, ask for a tool's explanation before its first use."

// speak is ask for what goes on to the model. Before that it looks which servers
// there are and asks the host's what they have, in the caller's own goroutine: a
// slow host holds up neither the chat nor a Stop.
func (s *Session) speak(ctx context.Context, f func() error) error {
	var offers []offer
	if has(s.first.Offered(), mcp) {
		offers = []offer{}
		open, cancel := s.whileOpen(ctx)
		defer cancel()
		s.look(open)
		if open.Err() != nil {
			return cmp.Or(ctx.Err(), ErrClosed)
		}
		for _, server := range s.serving() {
			o, err := s.offerOf(open, server)
			if open.Err() != nil {
				return cmp.Or(ctx.Err(), ErrClosed)
			}
			if err != nil {
				s.h.config.Log.Warn("a tool server gave no list of its tools", "chat", s.id, "server", server.name, "error", err)
			}
			offers = append(offers, o)
		}
	}
	return s.ask(ctx, func() error {
		s.offers = offers
		return f()
	})
}

// look sees which of the user's servers there are now. It returns early when ctx
// is done. After a panic of the host those of the last time stay.
func (s *Session) look(ctx context.Context) {
	_, _ = away(ctx, s, func() (struct{}, error) {
		s.user.look()
		return struct{}{}, nil
	})
}

// told says in the log's form which state of a server the model hears of.
func (o *offer) told() log.Server {
	if !o.listed {
		return log.Server{Entry: o.entry}
	}
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%q", o.about) // a hash takes everything
	for _, t := range o.tools {
		_, _ = fmt.Fprintf(h, "%q%q%q", t.Name, t.Description, t.Schema)
	}
	return log.Server{Entry: o.entry, Tools: hex.EncodeToString(h.Sum(nil)[:4])}
}

// isNews says whether the model, which knows of a state of the server, has to
// hear of this one. That a list can't be had just now is no news. Nor is a kept
// one that differs: it may be that of a chat in another folder, where the server
// has other tools.
func (o *offer) isNews(before log.Server) bool {
	now := o.told()
	switch {
	case now.Entry != before.Entry:
		return true
	case now.Tools == "" || now.Tools == before.Tools:
		return false
	default:
		return !o.kept || before.Tools == ""
	}
}

// news is due with what has changed at the servers since the model was told,
// which is all of it for one that forgets the rest. Their note comes first: of
// too many notes a compaction keeps the last ones, and those on commands matter
// more. room is what one thing may fill, in bytes.
func (s *Session) news(anew bool, room int) news {
	n := due(s.records, anew)
	known := map[string]log.Server{}
	if !anew {
		known = knownOn(s.records).servers
	}
	note, told := serversNote(known, s.offers, min(maxNote, room/8))
	if note == "" {
		return n
	}
	if n.told == nil {
		n.told = &log.Told{}
	}
	n.told.Servers = told
	n.notes = slices.Insert(n.notes, 0, note)
	return n
}

// serversNote tells of the servers that are not as the model knows them, in
// about so many bytes at most, and gives the same for the log. Without offers
// nobody has asked yet, so nothing can be said.
func serversNote(known map[string]log.Server, offers []offer, limit int) (note string, told map[string]*log.Server) {
	if offers == nil {
		return "", nil
	}
	told = map[string]*log.Server{}
	lines := map[string]string{}
	var changed []offer
	for _, o := range offers {
		if before, was := known[o.name]; !was || o.isNews(before) {
			now := o.told()
			told[o.name] = &now
			changed = append(changed, o)
		}
	}
	for name := range known {
		if !slices.ContainsFunc(offers, func(o offer) bool { return o.name == name }) {
			told[name] = nil
			lines[name] = oneLine(name) + ": no longer available"
			limit -= len(lines[name]) + 1
		}
	}
	if len(told) == 0 {
		return "", nil
	}
	if len(changed) > 0 {
		limit -= len(serversText)
		for i, text := range fitted(changed, limit) {
			lines[changed[i].name] = text
		}
	}
	names := make([]string, 0, len(lines))
	for name := range lines {
		names = append(names, name)
	}
	slices.Sort(names)
	var all []string
	if len(changed) > 0 {
		all = append(all, serversText)
	}
	for _, name := range names {
		all = append(all, lines[name])
	}
	return view.Note("servers", nil, strings.Join(all, "\n")), told
}

// fitted gives the text on each server. Those that take the most room go down to
// names first. If even the names are too many, each gets an equal part.
func fitted(offers []offer, limit int) []string {
	texts := make([]string, len(offers))
	order := make([]int, len(offers))
	size := 0
	for i, o := range offers {
		if texts[i] = o.whole(); len(texts[i]) > maxWhole {
			texts[i] = o.short(len(o.about), maxNames)
		}
		order[i] = i
		size += len(texts[i]) + 1
	}
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(len(texts[b]), len(texts[a])) })
	for _, i := range order {
		if size <= limit {
			return texts
		}
		size -= len(texts[i])
		texts[i] = offers[i].short(len(offers[i].about), maxNames)
		size += len(texts[i])
	}
	if size <= limit {
		return texts
	}
	part := limit / len(offers)
	for i, o := range offers {
		if len(texts[i]) >= part {
			rest := part - len(o.name) - len(":  .\n")
			about := min(len(o.about), rest/2)
			texts[i] = o.short(about, rest-about)
		}
	}
	return texts
}
