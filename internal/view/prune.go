package view

import (
	"cmp"

	"github.com/afrase/deshi/internal/log"
)

// Candidate is a completed call the model can set aside. The model sees a
// short title and chooses by call ID, never by file name or record number.
type Candidate struct {
	Call, Title   string
	Bytes, Images int
	Drop          []log.Drop
}

// Prunable lists only results the model has already seen on this path.
// In particular a call can't discard the output of a sibling in its reply.
func Prunable(records []log.Record) []Candidate {
	path := sent(records)
	dropped, _, _ := drops(path)
	commands := map[string]log.Command{}
	var all []Candidate
	seen := 0
	for _, r := range path {
		switch b := r.Body.(type) {
		case log.Reply:
			if !leftOut(b) {
				seen = len(all)
			}
		case log.Command:
			commands[b.Call] = b
		case log.Result:
			if b.How != log.HowEnded || b.Asks || b.Left {
				continue
			}
			c := candidate(r.N, commands[b.Call], b, dropped)
			if len(c.Drop) > 0 {
				all = append(all, c)
			}
		default:
		}
	}
	return all[:seen]
}

func candidate(n int64, cmd log.Command, r log.Result, dropped map[place]string) Candidate {
	c := Candidate{Call: r.Call}
	// A short result rarely pays for a new request and a lost cache hit.
	// Use the same references and final status line as automatic halving.
	file := cmp.Or(cmd.Out, r.Out)
	if _, gone := dropped[place{n, -1}]; !gone && file != "" && len(r.Text) >= 4096 {
		text := outputTaken(file, r.Text)
		if saved := len(r.Text) - len(text); saved >= 4096 {
			c.Bytes = saved
			c.Drop = append(c.Drop, log.Drop{N: n, Text: text})
		}
	}
	for _, w := range weigh(n, r.Images, dropped) {
		c.Drop = append(c.Drop, w.drop)
		c.Images++
	}
	if len(c.Drop) > 0 {
		c.Title = cmp.Or(log.Title(cmd.Command), cmd.Tool, "tool lookup")
		if cmd.Server != "" {
			c.Title = log.Title(cmd.Server + " " + cmd.Tool)
		}
	}
	return c
}
