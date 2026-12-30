package engine

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/notes"
	"github.com/afrase/deshi/internal/view"
)

// Server notes identify available servers. The model can ask mcp for a
// short list, then for the full description and schema of one tool.
const serversText = "Use `mcp` with `server` alone to list tools. Add `tool` to see its description and input schema."

const (
	maxNote  = 16 << 10
	maxHint  = 512  // bytes of chat-specific context from the host, never from an MCP server
	maxNames = 1500 // bytes of tool names to suggest after a miss
)

// speak is ask for what goes on to the model. Before that it looks which skills and
// servers there are and asks the host's what they have, not in the chat's goroutine:
// a slow disk or host holds up neither the chat nor a Stop.
//
// words are those of the user that may begin with /name. f gets the skill of that
// name, or nil.
func (s *Session) speak(ctx context.Context, words string, f func(*notes.NamedSkill) error) error {
	open, cancel := s.whileOpen(ctx)
	defer cancel()
	seen := s.lookForSkills(open)
	named := seen.NamedIn(words)
	if err := refusedSkill(named); err != nil {
		return err
	}
	offers := s.lookForServers(open)
	if open.Err() != nil {
		return cmp.Or(ctx.Err(), ErrClosed)
	}
	if seen != nil {
		seen.WithoutTexts()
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

// told keeps the fingerprint even though the note doesn't include the tools.
// A change can invalidate a description the model looked up earlier.
func (o *offer) told() log.Server {
	if !o.listed {
		return log.Server{Entry: o.entry, Display: "server"}
	}
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%q", o.about) // a hash takes everything
	for _, t := range o.tools {
		_, _ = fmt.Fprintf(h, "%q%q%q", t.Name, t.Description, t.Schema)
	}
	return log.Server{Entry: o.entry, Display: "server", Tools: hex.EncodeToString(h.Sum(nil)[:4])}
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
func (s *Session) news(anew bool, share int) notes.News {
	n := notes.Due(s.records, anew)
	var k notes.Known
	if !anew {
		k = notes.KnownOn(s.records)
		_, picked, _ := view.Picked(s.records)
		display := map[string]string{}
		if note, told := notes.SkillDisclosure(k, s.skills, min(notes.MaxSkillList, room(s.records, picked.Window)/8), display); note != "" {
			info := n.Tell(note)
			info.Skills, info.SkillDisplay = told, display
		}
	}
	if note, told := serversNote(k.Servers, s.offers, min(maxNote, share/8)); note != "" {
		n.Tell(note).Servers = told
	}
	return n
}

// serversNote announces new, changed and removed servers. Never include the
// catalogue, even if another chat or a check already fetched it.
func serversNote(known map[string]log.Server, offers []offer, limit int) (note string, told map[string]*log.Server) {
	if offers == nil { // nobody has looked yet
		return "", nil
	}
	told = map[string]*log.Server{}
	lines := map[string]string{}
	hints := map[string]string{}
	for _, o := range offers {
		before, was := known[o.name]
		if was && !o.isNews(before) {
			continue
		}
		now := o.told()
		told[o.name] = &now
		line := "- " + notes.OneLine(o.name)
		switch {
		case !was:
		case before.Entry != now.Entry:
			line += " (server changed)"
		case before.Tools == "":
			line += " (tools available)"
		default:
			line += " (tools changed)"
		}
		lines[o.name] = line
		if o.host && o.about != "" {
			hints[o.name] = notes.OneLine(o.about)
		}
	}
	var all []string
	if len(lines) > 0 {
		all = append(all, serversText)
		limit -= len(serversText)
	}
	for name := range known {
		if !slices.ContainsFunc(offers, func(o offer) bool { return o.name == name }) {
			told[name] = nil
			lines[name] = notes.OneLine(name) + ": no longer available"
		}
	}
	if len(told) == 0 {
		return "", nil
	}
	for _, line := range lines {
		limit -= len(line) + 1
	}
	for _, name := range slices.Sorted(maps.Keys(lines)) {
		line := lines[name]
		if hint := notes.Start(hints[name], min(maxHint, limit-len(": "))); hint != "" {
			line += ": " + hint
			limit -= len(": ") + len(hint)
		}
		all = append(all, line)
	}
	return view.Note("servers", nil, strings.Join(all, "\n")), told
}

// list follows Freehand's `mcp tools`: one short line per tool. A lookup by
// name gives the full text and schema without running the tool.
func (o *offer) list() string {
	var b strings.Builder
	b.WriteString(notes.OneLine(o.name) + ":")
	if about := notes.OneLine(o.about); about != "" {
		b.WriteString(" " + strings.TrimSuffix(about, ".") + ".")
	}
	if len(o.tools) == 0 {
		b.WriteString(" It has no tools.")
	}
	for _, t := range o.tools {
		b.WriteString("\n- " + notes.OneLine(t.Name))
		first, _, _ := strings.Cut(strings.TrimSpace(t.Description), "\n")
		if text := notes.OneLine(first); text != "" {
			runes := []rune(text)
			b.WriteString(": " + string(runes[:min(len(runes), 160)]))
		}
	}
	return b.String()
}

// names gives those of the tools that fit, and how many more there are.
func (o *offer) names(most int) string {
	names := make([]string, len(o.tools))
	for i, t := range o.tools {
		names[i] = notes.OneLine(t.Name)
	}
	all := strings.Join(names, ", ")
	if len(names) == 0 {
		return "It has no tools."
	}
	if len(all) <= most {
		return all
	}
	fit, size := 0, len("and 100 more")
	for _, name := range names {
		if size += len(name) + len(", "); size > most {
			break
		}
		fit++
	}
	if fit == 0 {
		return fmt.Sprintf("%d tools", len(names))
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:fit], ", "), len(names)-fit)
}

// explained is what the model gets that asks for one tool. Its last line stays
// when the rest is taken out to save room.
func (t Tool) explained(server string) finding {
	text := notes.OneLine(server+": "+t.Name) + "\n"
	if about := strings.TrimSpace(t.Description); about != "" {
		text += about + "\n"
	}
	if notes.TakesNothing(t.Schema) {
		return finding{log.HowEnded, text + "It takes no arguments.", "Call it with `arguments` {}.", t.Asks}
	}
	return finding{log.HowEnded, text + "Its arguments as a JSON Schema: " + string(t.Schema), "To call it, give its `arguments` too.", t.Asks}
}
