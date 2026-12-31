// Package view turns a chat's log into what the model is sent and what a
// screen shows. It is pure: the same records always give the same answer.
//
// Every function here takes the whole log from record 1 on, as the log
// package reads it.
package view

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/afrase/deshi/internal/log"
)

// Request is what the model is sent, in no vendor's form.
type Request struct {
	// CacheKey is the same for a chat and all its forks.
	CacheKey string
	System   string
	Tools    []log.Tool
	Messages []Message // the user's and the model's by turns, the user's first and last
}

// Message is the model's if Reply is set. If not, it is the user's:
// Results, one for each call of the reply before it, and then Parts. The
// images of the results are among those and say so, since not every API takes
// them in a result.
type Message struct {
	Reply   *Reply
	Results []Result
	Parts   []Part
}

// Reply is an earlier answer of the model.
type Reply struct {
	// Raw is the server's own JSON, set if the same server and model get
	// it back. Text and Calls say the same and serve all others.
	Raw json.RawMessage
	// NoReasoning says that reasoning in Raw no longer fits what stands
	// before it and has to be left out, where the API ties the two.
	NoReasoning bool
	// Forget says that all reasoning in Raw has to be left out, tied or not: the
	// server didn't take it back. NoReasoning is set then too.
	Forget bool
	Text   string // "" if there is none, or only space
	Calls  []Call
}

// Call is a use of a tool that the model asked for. Input has the arguments, as
// a JSON object, or for a command BashArgs returns them.
type Call struct {
	ID          string // the server's beside Raw, else the harness's own
	Tool        string
	Input       json.RawMessage
	Command     string
	Description string
	Wait        int  // seconds; 0: not said
	Bad         bool // the arguments were no use: they go back as {}
}

// BashArguments keeps the same command fields across all three APIs when
// changing models. Older calls still encode without a description.
type BashArguments struct {
	Command     string `json:"command"`
	Wait        int    `json:"wait,omitempty"`
	Description string `json:"description,omitempty"`
}

// BashArgs returns the arguments for a shell call when rebuilding a reply.
func (c Call) BashArgs() BashArguments {
	return BashArguments{Command: c.Command, Wait: c.Wait, Description: c.Description}
}

// Result answers the call with the same ID.
type Result struct {
	ID   string
	Text string
}

// Part is a text or an image.
type Part struct {
	Text   string
	Image  *log.Image
	Result string // the ID of the result that it belongs to; "" for none
}

// Build makes the next request. An error means the log breaks a rule that
// every server checks, so nothing may be sent.
func Build(records []log.Record) (Request, error) {
	session, ok := sessionOf(records)
	if !ok {
		return Request{}, errors.New("the chat doesn't begin with a session record")
	}
	req := Request{CacheKey: session.Original().ID, System: session.System, Tools: session.Offered()}
	var err error
	if req.Messages, err = messages(records); err != nil {
		return Request{}, err
	}
	if len(req.Messages) == 0 || req.Messages[len(req.Messages)-1].Reply != nil {
		return Request{}, errors.New("the last word is not the user's")
	}
	return req, nil
}

// Answered says whether the last word is the model's, so that a request
// needs another one after it. An error means there is nothing to go on from.
func Answered(records []log.Record) (bool, error) {
	all, err := messages(records)
	if err != nil {
		return false, err
	}
	if len(all) == 0 {
		return false, errors.New("nothing has been said in the chat yet")
	}
	return all[len(all)-1].Reply != nil, nil
}

func messages(records []log.Record) ([]Message, error) {
	b, err := build(records)
	return b.messages, err
}

// build goes through what the model is sent. Beside an error the builder has
// all up to there.
func build(records []log.Record) (*builder, error) {
	b, err := buildWith(records, nil)
	if err == nil {
		err = b.answered()
	}
	return b, err
}

func buildWith(records []log.Record, visit func(*builder, log.Record)) (*builder, error) {
	path := sent(records)
	b := &builder{by: pickedBy(records), open: map[string]string{}, skipped: map[string]bool{}}
	b.dropped, b.shrunk, b.forgot = drops(path)
	s, _ := sessionOf(records)
	first := s.Original()
	b.environment, b.folder = s.Environment, first.Folder
	b.groupContext = first.V >= 5
	for _, r := range path {
		if err := b.add(r); err != nil {
			return b, fmt.Errorf("record %d: %w", r.N, err)
		}
		if visit != nil {
			visit(b, r)
		}
	}
	return b, nil
}

// sent gives the part of the path that the model is sent: from the last
// compaction on.
func sent(records []log.Record) []log.Record {
	path := Path(records)
	for i, r := range slices.Backward(path) {
		if _, ok := r.Body.(log.Compact); ok {
			return path[i:]
		}
	}
	return path
}

// drops gives what was taken out, with what stands there instead, and the place
// of the last shrink that made earlier reasoning useless, 0 for none. forgot is
// that of the last one that took out nothing else, so that was what it was for.
func drops(path []log.Record) (dropped map[place]string, last, forgot int64) {
	dropped = map[place]string{}
	for _, r := range path {
		if s, ok := r.Body.(log.Shrink); ok {
			if !s.New {
				last = r.N
				if len(s.Drop) == 0 {
					forgot = r.N
				}
			}
			for _, d := range s.Drop {
				dropped[placeOf(d)] = d.Text
			}
		}
	}
	return dropped, last, forgot
}

// Path gives the records that count now, oldest first: from the last one
// back, and at a rewind on from the record it goes back to.
func Path(records []log.Record) []log.Record {
	var path []log.Record
	for i := len(records) - 1; i >= 0; {
		r := records[i]
		path = append(path, r)
		if b, ok := r.Body.(log.Rewind); ok {
			i = int(b.To) - 1 // record n is at n-1
		} else {
			i--
		}
	}
	slices.Reverse(path)
	return path
}

func sessionOf(records []log.Record) (log.Session, bool) {
	if len(records) == 0 {
		return log.Session{}, false
	}
	s, ok := records[0].Body.(log.Session)
	return s, ok
}

// Picked gives the last options record. It counts even when a rewind cut
// it: a rewind doesn't change the picked model.
func Picked(records []log.Record) (log.Record, log.Options, bool) {
	for _, r := range slices.Backward(records) {
		if o, ok := r.Body.(log.Options); ok {
			return r, o, true
		}
	}
	return log.Record{}, log.Options{}, false
}

// pickedBy names who will answer the next request.
func pickedBy(records []log.Record) log.By {
	_, o, _ := Picked(records)
	return log.By{o.API, o.URL, o.Model}
}

// place is something a shrink can drop: image i of the record n, or its
// text if i is -1.
type place struct {
	n int64
	i int
}

func placeOf(d log.Drop) place {
	if d.Image == nil {
		return place{d.N, -1}
	}
	return place{d.N, *d.Image}
}

type builder struct {
	environment, folder string // fixed when the original chat was created
	groupContext        bool
	first               int64 // first input in the current view

	by       log.By
	shrunk   int64            // reasoning before this shrink doesn't fit
	forgot   int64            // and none before this one is taken back
	dropped  map[place]string // what stands there instead
	messages []Message
	open     map[string]string // our id of each call without a result: the id it is sent with
	skipped  map[string]bool   // calls of replies that are left out
	size     size
}

func (b *builder) add(r log.Record) error {
	if len(b.messages) == 0 {
		b.first = r.N
	}
	switch body := r.Body.(type) {
	case log.Compact:
		b.say(b.input(r.N, log.Input{Told: body.Told, Files: body.Files, Images: body.Images, Text: body.Text})...)
	case log.Input:
		b.say(b.input(r.N, body)...)
	case log.Reply:
		return b.reply(r.N, body)
	case log.Result:
		return b.result(r.N, body)
	default: // for people and for repair
	}
	return nil
}

// input puts the user's own words last, since they are what to act on.
func (b *builder) input(n int64, in log.Input) []Part {
	var blocks []string
	if text := b.place(n, in.Told); text != "" {
		blocks = append(blocks, text)
	}
	blocks = append(blocks, in.Notes...)
	for _, f := range in.Files {
		blocks = append(blocks, instructions(f, b.environment == ""))
	}
	if b.groupContext && len(blocks) > 0 {
		blocks = []string{Tag("context", nil, strings.Join(blocks, "\n"))}
	}
	var parts []Part
	for _, text := range blocks {
		parts = append(parts, Part{Text: text})
	}
	parts = append(parts, b.pictures(n, in.Images)...)
	if !blank(in.Text) {
		parts = append(parts, Part{Text: in.Text})
	}
	return parts
}

// pictures gives the images of the record n, or what stands there instead.
func (b *builder) pictures(n int64, images []log.Image) []Part {
	var parts []Part
	for i := range images {
		if text, ok := b.dropped[place{n, i}]; ok {
			parts = append(parts, Part{Text: text})
		} else {
			parts = append(parts, Part{Image: &images[i]})
		}
	}
	return parts
}

// user gives the user's message that is being filled.
func (b *builder) user() *Message {
	if len(b.messages) == 0 || b.messages[len(b.messages)-1].Reply != nil {
		b.messages = append(b.messages, Message{})
	}
	return &b.messages[len(b.messages)-1]
}

func (b *builder) say(parts ...Part) {
	if len(parts) > 0 {
		m := b.user()
		m.Parts = append(m.Parts, parts...)
		b.size.parts(parts)
	}
}

func (b *builder) reply(n int64, r log.Reply) error {
	if err := b.answered(); err != nil {
		return err
	}
	if leftOut(r) {
		for _, c := range r.Calls {
			b.skipped[c.Call] = true
		}
		return nil
	}
	if len(b.messages) == 0 || b.messages[len(b.messages)-1].Reply != nil {
		return errors.New("a reply to nothing")
	}
	out := &Reply{}
	if !blank(r.Text) {
		out.Text = r.Text
	}
	if r.By == b.by && len(r.Raw) > 0 {
		out.Raw, out.NoReasoning, out.Forget = r.Raw, n < b.shrunk, n < b.forgot
	}
	for _, c := range r.Calls {
		id := c.Call
		if out.Raw != nil {
			id = c.ID
		}
		b.open[c.Call] = id
		out.Calls = append(out.Calls, Call{
			ID: id, Tool: cmp.Or(c.Tool, log.Bash), Input: c.Input, Command: c.Command, Description: c.Description, Wait: c.Wait, Bad: c.Bad != "",
		})
	}
	b.messages = append(b.messages, Message{Reply: out})
	if out.Raw == nil || out.NoReasoning || !b.size.counted(r.Usage) {
		b.size.reply(*out)
	}
	return nil
}

func (b *builder) result(n int64, r log.Result) error {
	if b.skipped[r.Call] {
		return nil
	}
	id, ok := b.open[r.Call]
	if !ok {
		return fmt.Errorf("a result for %s, which waits for none", r.Call)
	}
	delete(b.open, r.Call)
	text := r.Text
	if instead, ok := b.dropped[place{n, -1}]; ok {
		text = instead
	}
	m := b.user()
	m.Results = append(m.Results, Result{ID: id, Text: text})
	b.size.bytes += int64(len(text))
	parts := b.pictures(n, r.Images)
	for i := range parts {
		parts[i].Result = id
	}
	b.say(parts...)
	return nil
}

// answered checks that no call waits for a result.
func (b *builder) answered() error {
	for call := range b.open {
		return fmt.Errorf("the call %s has no result", call)
	}
	return nil
}

func blank(s string) bool { return strings.TrimSpace(s) == "" }
