package completions

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/orderedjson"
	"github.com/afrase/deshi/internal/view"
)

// Stream sends a body and reads the reply.
func (a *Adapter) Stream(ctx context.Context, body []byte, on func(api.Delta)) (log.Reply, error) {
	events, err := a.conn.Post(ctx, "/chat/completions", http.Header{}, body)
	if err != nil {
		return log.Reply{}, err
	}
	defer events.Close()
	sum := sha256.Sum256(body)
	r := reader{events: events, on: on, extra: map[string]any{}, seed: hex.EncodeToString(sum[:])}
	for !r.over && err == nil {
		var data []byte
		if data, err = events.Next(); err == nil {
			err = r.take(data)
		} else if r.reason != "" {
			err = nil // some servers just stop when all is said
			break
		}
	}
	switch {
	case ctx.Err() != nil:
		return r.part(), ctx.Err()
	case err != nil:
		return r.part(), err
	}
	return r.whole()
}

// chunk is a piece of the reply. Its fields are read one by one, as a server may
// give any of them a form of its own.
type chunk struct {
	Choices []struct {
		Delta  map[string]json.RawMessage
		Reason string `json:"finish_reason"`
	}
	Usage json.RawMessage
	Model any // in a string an odd one would break the reply
}

type usage struct {
	Input        int64 `json:"prompt_tokens"`
	InputDetails struct {
		Cached  int64 `json:"cached_tokens"`
		Written int64 `json:"cache_write_tokens"`
	} `json:"prompt_tokens_details"`
	Output        int64 `json:"completion_tokens"`
	OutputDetails struct {
		Reasoning int64 `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
	Cost json.RawMessage
}

// callPiece is a piece of a call. Later ones often have only the index.
type callPiece struct {
	Index    *int
	ID       string
	Function struct {
		Name      string
		Arguments json.RawMessage // text, but some servers write the object itself
	}
}

// broken has the reasons for an end that is none: the server gave up. The API has no
// word for it, so each server has its own. A call may look whole then and be half.
var broken = map[string]bool{"error": true, "abort": true, "aborted": true, "insufficient_system_resource": true}

// tooLong has the reasons that say that the reply was too long.
var tooLong = map[string]bool{"length": true, "max_tokens": true, "model_length": true}

// madeCall is a call as it comes in.
type madeCall struct {
	index     *int
	id, name  string
	arguments strings.Builder
	extra     map[string]any // what this code doesn't know, as a signature
}

// reader puts a reply together.
type reader struct {
	events *api.Events
	on     func(api.Delta)
	seed   string // for the ids of calls that have none

	text, thinking strings.Builder
	thinks         string         // the field that brings the thinking; some servers have it in two
	extra          map[string]any // the fields of the message that this code doesn't know
	calls          []*madeCall
	refused        bool
	reason         string // why the reply ended; "" while it hasn't
	model          string // the server's name of it
	used           *log.Usage
	over           bool // nothing more comes
}

func (r *reader) take(data []byte) error {
	if string(data) == "[DONE]" {
		r.over = true
		if r.reason == "" {
			return r.events.Broken("the reply ended before the model did")
		}
		return nil
	}
	var kind struct {
		Object string
		Error  json.RawMessage
	}
	if err := json.Unmarshal(data, &kind); err != nil {
		return r.events.Broken("the server sent an event that is not a JSON object")
	}
	if kind.Object == "error" || kind.Error != nil && string(kind.Error) != "null" {
		return r.events.Failure(data)
	}
	var c chunk
	if err := json.Unmarshal(data, &c); err != nil {
		return r.events.Broken("the server sent a piece of an unknown form")
	}
	if name, _ := c.Model.(string); name != "" {
		r.model = name
	}
	r.count(c.Usage)
	for _, choice := range c.Choices[:min(1, len(c.Choices))] { // only one was asked for
		if err := r.add(choice.Delta); err != nil {
			return err
		}
		if broken[choice.Reason] {
			return r.events.Broken("the server ended the reply before the model did: " + choice.Reason)
		}
		r.reason = cmp.Or(choice.Reason, r.reason)
	}
	r.over = r.reason != "" && len(c.Choices) == 0 && r.used != nil // the usage is the last to come
	return nil
}

// count takes the usage. What was read from the cache or written to it is counted
// apart; the server has both in the sum. A count of an odd form is no reason to
// lose a reply.
func (r *reader) count(raw json.RawMessage) {
	var u *usage
	if json.Unmarshal(raw, &u) != nil || u == nil {
		return
	}
	cached, written := u.InputDetails.Cached, u.InputDetails.Written
	r.used = &log.Usage{
		Input: max(0, u.Input-cached-written), CacheRead: cached, CacheWrite: written,
		Output: u.Output, Thinking: u.OutputDetails.Reasoning,
	}
	r.used.ReadCost(u.Cost)
	r.used.Model = r.model
}

func (r *reader) add(delta map[string]json.RawMessage) error {
	more := unknown(delta, "role", "content", "refusal", "tool_calls")
	var thought string
	if r.thinks, thought = thinkingIn(more, r.thinks); thought != "" {
		r.think(thought)
	}
	merge(r.extra, more)
	r.content(delta["content"])
	var no string
	if json.Unmarshal(delta["refusal"], &no) == nil && no != "" {
		r.refused = true
		r.say(no)
	}
	if len(delta["tool_calls"]) == 0 {
		return nil
	}
	var pieces []json.RawMessage
	if err := json.Unmarshal(delta["tool_calls"], &pieces); err != nil {
		return r.events.Broken("the server sent calls of an unknown form")
	}
	for _, raw := range pieces {
		var p callPiece
		if err := json.Unmarshal(raw, &p); err != nil {
			return r.events.Broken("the server sent a call of an unknown form")
		}
		r.call(p).add(p, raw)
	}
	return nil
}

func (r *reader) say(text string) {
	r.text.WriteString(text)
	r.on(api.Delta{Text: text})
}

func (r *reader) think(text string) {
	r.thinking.WriteString(text)
	r.on(api.Delta{Thinking: text})
}

// content takes a piece of the text. Some servers write a list, in which the
// thinking stands too. Then it is only for people: the API has no place for it.
func (r *reader) content(raw json.RawMessage) {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		if text != "" {
			r.say(text)
		}
		return
	}
	var parts []struct {
		Text     string
		Thinking []struct{ Text string }
	}
	_ = json.Unmarshal(raw, &parts) // what has another form is nothing to read
	for _, p := range parts {
		for _, t := range p.Thinking {
			r.think(t.Text)
		}
		if p.Text != "" {
			r.say(p.Text)
		}
	}
}

// call finds the call that a piece belongs to, or begins one. Not every server
// counts them, and some give all the same number and each an id.
func (r *reader) call(p callPiece) *madeCall {
	for _, c := range slices.Backward(r.calls) {
		same := p.ID == "" || c.id == "" || c.id == p.ID
		switch {
		case p.Index != nil && c.index != nil && *c.index != *p.Index:
			continue
		case p.Index != nil && c.index != nil && same:
			return c
		case p.Index == nil && (p.ID != "" && c.id == p.ID || p.ID == "" && p.Function.Name == ""):
			return c
		}
		break
	}
	c := &madeCall{index: p.Index, extra: map[string]any{}}
	r.calls = append(r.calls, c)
	return c
}

func (c *madeCall) add(p callPiece, raw json.RawMessage) {
	var text string
	if json.Unmarshal(p.Function.Arguments, &text) != nil {
		text = string(p.Function.Arguments)
	}
	if p.ID != "" && p.ID == c.id && p.Function.Name == c.name && text == c.arguments.String() {
		if _, err := orderedjson.ParseObject([]byte(text)); err == nil {
			return // the whole call once more, and nothing can follow a whole object
		}
	}
	c.id, c.name = cmp.Or(c.id, p.ID), cmp.Or(c.name, p.Function.Name)
	c.arguments.WriteString(text)
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fields) // it was read before
	merge(c.extra, unknown(fields, "index", "id", "type", "function"))
}

// part is what is worth keeping of a reply that isn't complete. The thinking is
// finished once something comes after it.
func (r *reader) part() log.Reply {
	reply := log.Reply{Text: r.text.String(), Usage: r.used}
	if r.text.Len() > 0 || r.calls != nil {
		reply.Thinking = r.thinking.String()
	}
	return reply
}

// whole is the complete reply.
func (r *reader) whole() (log.Reply, error) {
	reply := log.Reply{Text: r.text.String(), Thinking: r.thinking.String(), Usage: r.used}
	cut := tooLong[r.reason]
	back := orderedjson.Object{{Name: "role", Value: json.RawMessage(`"assistant"`)}, {Name: "content", Value: json.RawMessage("null")}}
	var err error
	add := func(o orderedjson.Object, name string, v any) orderedjson.Object {
		raw, e := orderedjson.Encode(v)
		err = cmp.Or(err, e)
		return o.With(name, raw)
	}
	if strings.TrimSpace(reply.Text) != "" {
		back = add(back, "content", reply.Text)
	}
	for _, name := range sorted(r.extra) {
		back = add(back, name, plain(r.extra[name]))
	}
	var calls []orderedjson.Object
	ids := map[string]bool{"": true}
	type sent struct{ id, name, input string }
	seen := map[sent]bool{}
	for i, c := range r.calls {
		input := json.RawMessage(cmp.Or(c.arguments.String(), "{}"))
		_, bad := orderedjson.ParseObject(input)
		if cut && i == len(r.calls)-1 && (bad != nil || c.arguments.Len() == 0) {
			reply.Half = true
			break
		}
		same := sent{c.id, c.name, string(input)}
		if c.id != "" && seen[same] {
			continue // one call that was sent twice, and each would be run
		}
		seen[same] = true
		if ids[c.id] { // nine letters and digits, as some models want it
			sum := sha256.Sum256(fmt.Append(nil, r.seed, i))
			c.id = hex.EncodeToString(sum[:])[:9]
		}
		ids[c.id] = true
		made := log.Call{ID: c.id, Tool: api.ToolName(c.name), Input: input}
		reply.Calls = append(reply.Calls, made)
		if bad != nil {
			input = json.RawMessage("{}") // not every server takes back what it can't read, and made has what came
		}
		o := add(nil, "id", made.ID)
		o = add(o, "type", "function")
		o = add(o, "function", called{made.Tool, string(input)})
		for _, name := range sorted(c.extra) {
			o = add(o, name, plain(c.extra[name]))
		}
		calls = append(calls, o)
	}
	if calls != nil {
		back = add(back, "tool_calls", calls)
	}
	switch {
	case r.refused || r.reason == "content_filter":
		reply.Stop = log.StopRefusal
	case cut:
		reply.Stop = log.StopLength
	case calls != nil: // whatever the reason says
		reply.Stop = log.StopToolUse
	default:
		reply.Stop = log.StopEnd
	}
	if err == nil {
		reply.Raw, err = orderedjson.Encode(back)
	}
	return reply, err
}

// thinkingIn gives the first field with something in it that people can read of
// the model's thinking. If one has been found before, no other counts: some
// servers send the same words in two.
func thinkingIn(fields map[string]any, name string) (found, text string) {
	names := []string{name}
	if name == "" {
		names = sorted(fields)
	}
	for _, n := range names {
		if view.IsThought(n) {
			if text = readable(fields[n]); text != "" {
				return n, text
			}
		}
	}
	return name, ""
}

// readable gives the words in a field: it is a text itself, or a list of objects
// that have one.
func readable(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case []any:
		var all strings.Builder
		for _, item := range v {
			o, _ := item.(map[string]any)
			for _, name := range []string{"text", "summary", "thinking"} {
				if s, ok := o[name].(string); ok {
					all.WriteString(s)
				}
			}
		}
		return all.String()
	default:
		return ""
	}
}
