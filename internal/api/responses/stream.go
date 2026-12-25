package responses

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/log"
)

// Stream sends a body and reads the reply.
func (a *Adapter) Stream(ctx context.Context, body []byte, on func(api.Delta)) (log.Reply, error) {
	events, err := a.conn.Post(ctx, "/responses", http.Header{}, body)
	if err != nil {
		return log.Reply{}, err
	}
	defer events.Close()
	r := reader{events: events, items: map[int]*output{}}
	r.text.on = func(s string) { on(api.Delta{Text: s}) }
	r.thinking.on = func(s string) { on(api.Delta{Thinking: s}) }
	for r.end == nil && err == nil {
		var data []byte
		if data, err = events.Next(); err == nil {
			err = r.take(data)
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

// event has the fields of all events that matter here.
type event struct {
	Index    int `json:"output_index"`
	Content  int `json:"content_index"`
	Summary  int `json:"summary_index"`
	Item     json.RawMessage
	Delta    string
	Response *response
}

// response is the reply as it stands in the last event.
type response struct {
	ID, Status string

	Output     []json.RawMessage
	Usage      json.RawMessage
	Incomplete struct{ Reason string } `json:"incomplete_details"`
}

type usage struct {
	Input        int64 `json:"input_tokens"`
	InputDetails struct {
		Cached  int64 `json:"cached_tokens"`
		Written int64 `json:"cache_write_tokens"`
	} `json:"input_tokens_details"`
	Output        int64 `json:"output_tokens"`
	OutputDetails struct {
		Reasoning int64 `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
}

// output is one item of the reply.
type output struct {
	raw    json.RawMessage
	done   bool            // raw is all of it
	pieces strings.Builder // of its text or its arguments, for a server that never sends the whole
}

// reader puts a reply together.
type reader struct {
	events         *api.Events
	items          map[int]*output // by their place in the reply
	text, thinking words
	thinks         string // the event that brings the thinking; some servers send it twice, short and in full
	end            *response
}

func (r *reader) take(data []byte) error {
	var kind struct {
		Type  string
		Error json.RawMessage
	}
	if err := json.Unmarshal(data, &kind); err != nil {
		return r.events.Broken("the server sent an event that is not a JSON object")
	}
	if kind.Type == "" && kind.Error != nil { // as gateways write it
		kind.Type = "error"
	}
	switch kind.Type {
	case "error", "response.failed":
		return r.events.Failure(data)
	case "response.completed", "response.incomplete", "response.output_item.added", "response.output_item.done",
		"response.output_text.delta", "response.refusal.delta", "response.function_call_arguments.delta",
		"response.reasoning_summary_text.delta", "response.reasoning_text.delta":
	default: // what is only for show, or newer than this code
		return nil
	}
	var e event
	if err := json.Unmarshal(data, &e); err != nil {
		return r.events.Broken("the server sent a " + kind.Type + " of an unknown form")
	}
	place := fmt.Sprint(e.Index, e.Content, e.Summary)
	switch kind.Type {
	case "response.completed", "response.incomplete":
		if e.Response == nil {
			return r.events.Broken("the server sent a " + kind.Type + " with no reply in it")
		}
		if e.Response.Status == "failed" {
			return r.events.Failure(data)
		}
		r.end = e.Response
		if r.end.Status == "" {
			r.end.Status = strings.TrimPrefix(kind.Type, "response.")
		}
	case "response.output_item.added":
		r.item(e.Index).raw = e.Item
	case "response.output_item.done":
		if _, err := api.ParseObject(e.Item); err != nil {
			return r.events.Broken("the server sent an item of an unknown form")
		}
		if r.item(e.Index).done { // a server that counts none of them
			e.Index = len(r.items)
		}
		*r.item(e.Index) = output{raw: e.Item, done: true}
		r.thinking.close()
	case "response.output_text.delta", "response.refusal.delta":
		o := r.item(e.Index)
		if o.raw == nil { // not every server says that an item begins
			o.raw = json.RawMessage(`{"type":"message","role":"assistant","content":[]}`)
		}
		o.pieces.WriteString(e.Delta)
		r.text.add(place, e.Delta)
	case "response.function_call_arguments.delta":
		r.item(e.Index).pieces.WriteString(e.Delta)
	default:
		if r.thinks = cmp.Or(r.thinks, kind.Type); r.thinks == kind.Type {
			r.thinking.add(place, e.Delta)
		}
	}
	return nil
}

func (r *reader) item(i int) *output {
	if r.items[i] == nil {
		r.items[i] = &output{}
	}
	return r.items[i]
}

// words are the text or the thinking of a reply as they come.
type words struct {
	on     func(string)
	all    strings.Builder
	place  string // the part that gave the last piece
	closed int    // how much of it belongs to parts that are over
}

// add puts a paragraph between one part and the next.
func (w *words) add(place, piece string) {
	if piece == "" {
		return
	}
	if w.all.Len() > 0 && place != w.place {
		w.close()
		piece = "\n\n" + piece
	}
	w.place = place
	w.all.WriteString(piece)
	w.on(piece)
}

func (w *words) close() { w.closed = w.all.Len() }

// part is what is worth keeping of a reply that isn't complete.
func (r *reader) part() log.Reply {
	return log.Reply{Text: r.text.all.String(), Thinking: r.thinking.all.String()[:r.thinking.closed], Usage: r.usage()}
}

// usage counts what was read from the cache or written to it apart. The server
// has both in the sum.
func (r *reader) usage() *log.Usage {
	var u *usage
	if r.end == nil || json.Unmarshal(r.end.Usage, &u) != nil || u == nil {
		return nil // a count of an odd form is no reason to lose a reply
	}
	cached, written := u.InputDetails.Cached, u.InputDetails.Written
	return &log.Usage{
		Input: max(0, u.Input-cached-written), CacheRead: cached, CacheWrite: written,
		Output: u.Output, Thinking: u.OutputDetails.Reasoning,
	}
}

// whole is the complete reply.
func (r *reader) whole() (log.Reply, error) {
	var reply log.Reply
	refused := false
	raws := []json.RawMessage{}
	keep := 0 // reasoning at the end belongs to something that never came, and is refused alone
	for n, o := range r.outputs() {
		var i item
		if json.Unmarshal(o.raw, &i) != nil {
			return r.part(), r.events.Broken("the server sent an item of an unknown form")
		}
		raw, call, err := r.finish(o, i, n)
		if err != nil {
			return r.part(), err
		}
		if raw == nil {
			reply.Half = reply.Half || i.Type == "function_call"
			continue
		}
		if call != nil {
			reply.Calls = append(reply.Calls, *call)
		}
		refused = refused || slices.ContainsFunc(i.Content, func(p part) bool { return p.Type == "refusal" })
		if raws = append(raws, raw); i.Type != "reasoning" {
			keep = len(raws)
		}
	}
	reply.Text, reply.Thinking, reply.Usage = r.text.all.String(), r.thinking.all.String(), r.usage()
	reply.Stop = r.stop(refused, len(reply.Calls) > 0)
	var err error
	reply.Raw, err = api.Encode(raws[:keep])
	return reply, err
}

// outputs gives the items in their order. If one was not sent whole, the last
// event may have all of them. Words that never came live are passed on now.
func (r *reader) outputs() []*output {
	var all []*output
	whole := true
	for _, i := range slices.Sorted(maps.Keys(r.items)) {
		all = append(all, r.items[i])
		whole = whole && r.items[i].done
	}
	if last := r.end.Output; !whole && len(last) >= len(all) || len(all) == 0 {
		all = nil
		for _, raw := range last {
			all = append(all, &output{raw: raw, done: true})
		}
	}
	said, thought := r.text.all.Len() == 0, r.thinking.all.Len() == 0
	for n, o := range all {
		var i item
		_ = json.Unmarshal(o.raw, &i) // whole says it
		texts, thoughts := i.texts()
		for k, s := range texts {
			if said {
				r.text.add(fmt.Sprint(n, k), s)
			}
		}
		for k, s := range thoughts {
			if thought {
				r.thinking.add(fmt.Sprint(n, k), s)
			}
		}
	}
	return all
}

func (r *reader) stop(refused, calls bool) string {
	switch {
	case refused:
		return log.StopRefusal
	case r.end.Status == "incomplete" && r.end.Incomplete.Reason == "content_filter":
		return log.StopRefusal
	case r.end.Status == "incomplete":
		return log.StopLength
	case calls:
		return log.StopToolUse
	default:
		return log.StopEnd
	}
}

// finish gives an item as it has to go back, and the call if it is one. nil is
// for one that can't: a call that never ended, or a message with nothing in it.
func (r *reader) finish(o *output, i item, n int) (json.RawMessage, *log.Call, error) {
	switch i.Type {
	case "message":
		if said, _ := i.texts(); len(said) > 0 {
			return o.raw, nil, nil
		}
		if o.done || strings.TrimSpace(o.pieces.String()) == "" {
			return nil, nil, nil
		}
		raw, err := with(o.raw, "content", []any{textPart{"output_text", o.pieces.String()}})
		return raw, nil, err
	case "function_call":
		if i.Status == "incomplete" || !o.done && r.end.Status != "completed" || o.done && i.Status == "in_progress" {
			return nil, nil, nil
		}
		input := o.pieces.String()
		if i.Arguments != nil {
			input = cmp.Or(*i.Arguments, input)
		}
		c := log.Call{
			ID: cmp.Or(i.CallID, i.ID, fmt.Sprintf("call_%s_%d", r.end.ID, n)), Tool: api.ToolName(i.Name),
			Input: json.RawMessage(cmp.Or(input, "{}")),
		}
		sent := string(c.Input)
		if _, err := api.ParseObject(c.Input); err != nil {
			sent = "{}" // not every server takes back what it can't read, and c has what came
		}
		raw, err := o.raw, error(nil)
		change := func(name string, is *string, want string) {
			if err == nil && (is == nil || *is != want) {
				raw, err = with(raw, name, want)
			}
		}
		change("call_id", &i.CallID, c.ID)
		change("name", &i.Name, c.Tool)
		change("arguments", i.Arguments, sent)
		if err != nil {
			return nil, nil, err
		}
		return raw, &c, nil
	default:
		return o.raw, nil, nil
	}
}

// with changes one field of an item and leaves the others as they came.
func with(raw json.RawMessage, name string, value any) (json.RawMessage, error) {
	o, err := api.ParseObject(raw)
	if err != nil {
		return nil, err
	}
	v, err := api.Encode(value)
	if err != nil {
		return nil, err
	}
	return api.Encode(o.With(name, v))
}
