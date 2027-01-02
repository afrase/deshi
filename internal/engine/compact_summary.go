package engine

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/afrase/deshi/internal/log"
	format "github.com/afrase/deshi/internal/notes"
	"github.com/afrase/deshi/internal/prompts"
	"github.com/afrase/deshi/internal/shell"
	"github.com/afrase/deshi/internal/view"
)

const (
	maxSummary = 32 << 10
	// leastRoom is what a compaction may always fill, in bytes: the share of a
	// window of 8,000 tokens.
	leastRoom = 6_000
)

var (
	chatFile  = view.Shown("log.jsonl")
	plainText = prompts.CompactPlain()
	// summaryIn also recognizes this exact suffix in older logs.
	whereText = " " + prompts.CompactLog()
)

// room is how many bytes a compaction may fill: a share of the window. If the
// server refuses requests, the window may be smaller than anybody said. Then it
// is a quarter of the smallest one that was refused. And if there was no reply
// since, it is a quarter of the largest one that was taken before, so that a
// second compaction, after a first one that was still too much, gets the least.
//
// All of it is read off the log, so it holds after a restart too.
func room(records []log.Record, window int64) int {
	const most = math.MaxInt64
	var size, taken int64
	least, now := int64(most), int64(most) // now: since the last reply or compaction
	var model log.By
	for _, r := range records {
		switch b := r.Body.(type) {
		case log.Options:
			if by := (log.By{b.API, b.URL, b.Model}); by != model {
				model, least, taken = by, most, 0
			}
			now = most // the last refusals were for a field that is no longer sent
		case log.Shrink:
			if b.New { // or for images that aren't
				now = most
			}
		case log.Compact:
			least, now, taken = min(least, now), most, 0
		case log.Request:
			size = b.Bytes
		case log.Reply:
			if b.Cut {
				continue
			}
			least, now, taken = min(least, now), most, max(taken, size)
			if size >= least { // so the size was not the reason
				least = most
			}
		case log.Void:
			if kind := ErrorKind(b.Error.Kind); kind == KindTooBig || kind == KindRefused {
				now = min(now, size)
			}
		default:
		}
	}
	if now < most {
		least = min(least, now, taken)
	}
	return int(min(int64(share(window)), max(least/4, leastRoom)))
}

// anew makes the message that the model goes on from: a summary or what
// stands for one, what it has to know of its commands, the instruction files
// as they are now, and the latest user input. All together it fills no
// more than its room, and the three texts a third of that each.
func (s *Session) anew(how, text string) log.Compact {
	all := room(s.records, s.turn.plan.Options.Window)
	third := all / 3
	earlier, now := said(s.records)
	news := s.news(true)
	c := log.Compact{Told: news.Told, Files: s.instructions(third)}
	used := 0
	for _, f := range c.Files {
		used += len(f.Text)
	}

	state, more := fitting(news.Notes, third/2)
	c.More = more // the file has them then, as the text says
	if len(more) > 0 {
		news.Told.Servers = nil // theirs is among those, so it is told again
	} else if c.Told != nil && len(c.Told.Servers) > 0 {
		c.CatalogBytes = len(news.Notes[0])
	}
	left := min(third, maxSummary) - len(state) - len(whereText) - len(view.Tag("summary", nil, ""))
	if how == log.CompactPlain {
		text = plainText + listed(earlier, left-len(plainText))
	} else if part := shell.Cut(text, chatFile, left); part != text {
		c.Whole, text = text, part // the file has it then, as the cut says
	}
	c.Text = view.Tag("summary", nil, text+whereText)
	if how == log.CompactModel && c.Whole == "" && summaryIn(c.Text) != text {
		c.Whole = text // it had a tag that would have ended the block
	}
	used += len(c.Text) + len(state)

	images := 0
	if how == log.CompactModel {
		images = max(0, all-used-third) / (view.ImageTokens * 3)
	}
	var before, mine, prior string
	before, mine, c.Images = again(now, news.Notes, third, images)
	if how == log.CompactModel && s.turn.summary.by == log.CompactByUser {
		// A manual compaction has a turn of its own. The request belongs
		// to an earlier turn, not to the work that starts after the summary.
		prior = priorRequest(earlier, third-len(before)-len(mine)-1)
	}
	c.Text = format.Joined("\n", c.Text, prior, before, state, mine) // the notes in the order they are true
	return c
}

func priorRequest(earlier []log.Input, limit int) string {
	for _, in := range slices.Backward(earlier) {
		if strings.TrimSpace(in.Text) == "" {
			continue
		}
		heading := prompts.CompactPrior() + "\n"
		text := shell.Cut(in.Text, chatFile, max(0, limit-len(heading)))
		if len(heading)+len(text) > limit {
			return "" // not even the omission notice fits
		}
		return heading + text
	}
	return ""
}

// said gives what the user and the harness said on the path: before the last
// turn, and in it.
func said(records []log.Record) (earlier, now []log.Input) {
	for _, r := range view.Path(records) {
		switch b := r.Body.(type) {
		case log.Turn:
			earlier, now = append(earlier, now...), nil
		case log.Input:
			now = append(now, b)
		default:
		}
	}
	return earlier, now
}

// fitting gives the newest notes that fit, and those that don't. A note is
// there whole or not at all, since half of one has no end.
func fitting(notes []string, limit int) (text string, more []string) {
	first := len(notes)
	for first > 0 && len(notes[first-1]) < limit {
		first--
		limit -= len(notes[first]) + 1
	}
	if first == 0 {
		return strings.Join(notes, "\n"), nil
	}
	missing := view.Tag("omitted", nil, fmt.Sprintf("%d more are in %q.", first, chatFile))
	return format.Joined("\n", missing, strings.Join(notes[first:], "\n")), notes[:first]
}

// listed gives the newest messages that fit, the oldest first, and only a
// part of a long one.
func listed(messages []log.Input, limit int) string {
	const heading = " What the user wrote last, the oldest first:"
	limit -= len(heading)
	var list []string
	for _, in := range slices.Backward(messages) {
		if strings.TrimSpace(in.Text) == "" {
			continue
		}
		item := "\n- " + shell.Cut(strings.TrimSpace(in.Text), chatFile, min(2000, limit-len("\n- \n")))
		if limit -= len(item); limit < 0 {
			break
		}
		list = append(list, item)
	}
	if len(list) == 0 {
		return ""
	}
	slices.Reverse(list)
	return heading + strings.Join(list, "") + "\n"
}

// again gives what was said in the turn that goes on, word for word if it
// fits, and its newest images. Other images are named. The notes are apart, and
// without those in known, which are said anyway.
func again(now []log.Input, known []string, limit, images int) (told, text string, sent []log.Image) {
	var notes, texts []string
	var all []log.Image
	for _, in := range now {
		all = append(all, in.Images...)
	}
	named := max(0, len(all)-images)
	seen := 0
	for _, in := range now {
		for _, note := range withoutLists(in) {
			if !slices.Contains(known, note) {
				notes = append(notes, note)
			}
		}
		var lines []string
		for _, i := range in.Images {
			if seen++; seen <= named {
				lines = append(lines, "[image: "+strconv.Quote(view.Shown(i.File))+"]")
			}
		}
		texts = append(texts, format.Joined("\n", append(lines, in.Text)...))
	}
	told, _ = fitting(notes, limit/2) // the file has all of them, in their messages
	return told, shell.Cut(format.Joined("\n\n", texts...), chatFile, limit-len(told)), all[named:]
}

// withoutLists gives the notes of a message but for those on the servers and the
// skills, which are told anew, and the text of a skill, which is so long that it would
// push out the others. The first ones are the lists, and that text is the last.
func withoutLists(in log.Input) []string {
	if in.Told != nil && in.Told.ContextPercent != 0 {
		return nil // A context estimate stands alone and expires on compaction.
	}
	notes := in.Notes
	if in.Told != nil && in.Told.Servers != nil {
		notes = notes[1:]
	}
	if in.Told != nil && in.Told.Skills != nil {
		notes = notes[1:]
	}
	if in.Skill != nil {
		notes = notes[:len(notes)-1]
	}
	return notes
}

// filled is how much of its room a compaction took.
func filled(c log.Compact) int {
	n := len(c.Text)
	for _, f := range c.Files {
		n += len(f.Text)
	}
	return n
}
