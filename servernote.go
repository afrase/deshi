package deshi

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// What the note on the servers may take, in bytes. A server whose lines take
// more than maxWhole has only the names of its tools there.
const (
	maxWhole = 10 << 10
	maxNote  = 16 << 10
)

const serversText = "For the tool mcp. An argument with ? may be left out, and one without a type is a string. " +
	"Where only names stand, ask for a tool's explanation before its first use."

// speak is ask for what goes on to the model. Before that it looks which skills and
// servers there are and asks the host's what they have, not in the chat's goroutine:
// a slow disk or host holds up neither the chat nor a Stop.
//
// words are those of the user that may begin with /name. f gets the skill of that
// name, or nil.
func (s *Session) speak(ctx context.Context, words string, f func(*namedSkill) error) error {
	open, cancel := s.whileOpen(ctx)
	defer cancel()
	seen := s.lookForSkills(open)
	named := seen.namedIn(words)
	if err := named.refused(); err != nil {
		return err
	}
	offers := s.lookForServers(open)
	if open.Err() != nil {
		return cmp.Or(ctx.Err(), ErrClosed)
	}
	if seen != nil {
		seen.withoutTexts()
	}
	return s.ask(ctx, func() error {
		s.offers = offers
		if seen != nil { // else a fault has kept it from looking
			s.skills = seen
		}
		return f(named)
	})
}

// lookForServers gives what the servers have now, nil in a chat without the tool for
// them. It returns early when ctx is done.
func (s *Session) lookForServers(ctx context.Context) []offer {
	if !has(s.first.Offered(), mcp) {
		return nil
	}
	offers := []offer{}
	s.look(ctx)
	for _, server := range s.serving() {
		if ctx.Err() != nil {
			break
		}
		o, err := s.offerOf(ctx, server)
		if err != nil && ctx.Err() == nil {
			s.h.config.Log.Warn("a tool server gave no list of its tools", "chat", s.id, "server", server.name, "error", err)
		}
		offers = append(offers, o)
	}
	return offers
}

// look sees which of the user's servers there are now. It returns early when ctx
// is done. After a panic of the host those of the last time stay.
func (s *Session) look(ctx context.Context) {
	_, _ = away(ctx, s, func() (struct{}, error) {
		s.user.look()
		return struct{}{}, nil
	})
}

// told describes the full note. fitted records any shortening for this request.
func (o *offer) told() log.Server {
	if !o.listed {
		return log.Server{Entry: o.entry, Display: "server"}
	}
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%q", o.about) // a hash takes everything
	for _, t := range o.tools {
		_, _ = fmt.Fprintf(h, "%q%q%q", t.Name, t.Description, t.Schema)
	}
	return log.Server{Entry: o.entry, Display: "signatures", Tools: hex.EncodeToString(h.Sum(nil)[:4])}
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
// more. share is what one thing may fill, in bytes.
//
// The same goes for the skills, whose note is the second. But one that forgets the
// rest is told of them only with the next message or request, so they take no room
// from the summary.
func (s *Session) news(anew bool, share int) news {
	n := due(s.records, anew)
	var k known
	if !anew {
		k = knownOn(s.records)
		picked, _ := lastOptions(s.records)
		display := map[string]string{}
		if note, told := skillDisclosure(k, s.skills, min(maxSkillList, room(s.records, picked.Window)/8), display); note != "" {
			info := n.tell(note)
			info.Skills, info.SkillDisplay = told, display
		}
	}
	if note, told := serversNote(k.servers, s.offers, min(maxNote, share/8)); note != "" {
		n.tell(note).Servers = told
	}
	return n
}

// tell puts a note in front of the others, and gives what the log says of them.
func (n *news) tell(note string) *log.Told {
	if n.told == nil {
		n.told = &log.Told{}
	}
	n.notes = slices.Insert(n.notes, 0, note)
	return n.told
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
		for i, text := range fitted(changed, limit, told) {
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
func fitted(offers []offer, limit int, told map[string]*log.Server) []string {
	short := func(o offer, about, names int) string {
		if o.listed {
			display := "names"
			if len(o.names(math.MaxInt)) > names {
				display = "partial"
			}
			told[o.name].Display = display
		}
		return o.short(about, names)
	}
	texts := make([]string, len(offers))
	order := make([]int, len(offers))
	size := 0
	for i, o := range offers {
		if texts[i] = o.whole(); len(texts[i]) > maxWhole {
			texts[i] = short(o, len(o.about), maxNames)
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
		texts[i] = short(offers[i], len(offers[i].about), maxNames)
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
			texts[i] = short(o, about, rest-about)
		}
	}
	return texts
}
