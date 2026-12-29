package view

import (
	"cmp"
	"slices"

	"github.com/afrase/deshi/internal/log"
)

// History gives the records a screen shows: the path, and what is so now
// although a rewind cut the record that says it. That is the picked model,
// the end of each command that is shown, and right after a rewind the
// start and the result of each of this chat's commands that still ran.
func History(records []log.Record) []log.Record {
	commands := findCommands(records)
	path := Path(records)
	onPath := map[int64]bool{}
	for _, r := range path {
		onPath[r.N] = true
	}
	shown := map[string]bool{}
	revived := map[int64][]*command{} // by the rewind they outlived
	for _, r := range path {
		switch b := r.Body.(type) {
		case log.Command:
			shown[b.Call] = true
		case log.Rewind:
			for _, c := range commands {
				if !shown[c.call] && c.outlived(r.N) {
					shown[c.call] = true
					revived[r.N] = append(revived[r.N], c)
				}
			}
		default:
		}
	}

	var extra []log.Record
	if r, _, ok := Picked(records); ok && !onPath[r.N] {
		extra = append(extra, r)
	}
	for _, c := range commands {
		if c.end != nil && shown[c.call] && !onPath[c.end.N] {
			extra = append(extra, *c.end)
		}
	}
	started := map[string]bool{}
	all := slices.Concat(path, extra)
	slices.SortFunc(all, func(a, b log.Record) int { return cmp.Compare(a.N, b.N) })

	var history []log.Record
	for _, r := range all {
		switch b := r.Body.(type) {
		case log.Command:
			started[b.Call] = true
		case log.Ended:
			if !started[b.Call] {
				continue // its command was cut, or comes below
			}
		default:
		}
		history = append(history, r)
		for _, c := range revived[r.N] {
			started[c.call] = true
			history = append(history, *c.start, *c.result)
			if c.end != nil && c.end.N < r.N {
				history = append(history, *c.end)
			}
		}
	}
	return history
}

// command is what the whole log says of one of this chat's commands or, if
// it is foreign, of the chat's this one was copied from.
type command struct {
	call               string
	start, result, end *log.Record
	foreign            bool
}

// outlived says whether the command, started before the rewind n, still
// ran then, itself or what it left behind.
func (c *command) outlived(n int64) bool {
	if c.foreign || c.result == nil || c.start.N > n {
		return false
	}
	if c.end != nil && c.end.N < n {
		e, ok := c.end.Body.(log.Ended)
		return ok && e.Left
	}
	r, ok := c.result.Body.(log.Result)
	return ok && (r.How == log.HowRunning || r.Left)
}

// findCommands gives the commands in the order they were started.
func findCommands(records []log.Record) []*command {
	var copied int64
	if s, ok := sessionOf(records); ok && s.From != nil {
		copied = s.From.At
	}
	var all []*command
	byCall := map[string]*command{}
	for i := range records {
		r := &records[i]
		switch b := r.Body.(type) {
		case log.Command:
			c := &command{call: b.Call, start: r, foreign: r.N <= copied}
			all = append(all, c)
			byCall[b.Call] = c
		case log.Result:
			if c := byCall[b.Call]; c != nil {
				c.result = r
			}
		case log.Ended:
			if c := byCall[b.Call]; c != nil {
				c.end = r
			}
		default:
		}
	}
	return all
}

// With appends trial records without changing the log or the original slice.
func With(records []log.Record, more ...log.Body) []log.Record {
	records = slices.Clip(records)
	for _, b := range more {
		records = append(records, log.Record{N: int64(len(records)) + 1, Body: b})
	}
	return records
}
