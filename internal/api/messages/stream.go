package messages

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"strings"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/orderedjson"
)

// Stream sends a body and reads the reply.
func (a *Adapter) Stream(ctx context.Context, body []byte, on func(api.Delta)) (log.Reply, error) {
	events, err := a.conn.Post(ctx, "/messages", api.MessagesHeader(), body)
	if err != nil {
		return log.Reply{}, err
	}
	defer events.Close()
	r := reader{events: events, on: on, blocks: map[int]*block{}}
	for !r.over && err == nil {
		var data []byte
		if data, err = events.Next(); err == nil {
			err = r.take(data)
		}
	}
	// The stop reason comes after all blocks, so what breaks later is no
	// matter. Without one the reply isn't complete.
	switch {
	case ctx.Err() != nil:
		return r.part(), ctx.Err()
	case r.stop != "":
		return r.whole()
	case err == nil:
		err = events.Broken("the reply ended without a stop reason")
	}
	return r.part(), err
}

// stops has our words for the API's.
var stops = map[string]string{
	"end_turn":                      log.StopEnd,
	"stop_sequence":                 log.StopEnd,
	"tool_use":                      log.StopToolUse,
	"max_tokens":                    log.StopLength,
	"model_context_window_exceeded": log.StopWindow,
	"refusal":                       log.StopRefusal,
}

// event has the fields of all events that matter here.
type event struct {
	Index   int
	Message struct {
		Model any // in a string an odd one would break the reply
		Usage json.RawMessage
	}
	Block json.RawMessage `json:"content_block"`
	Delta delta
	Usage json.RawMessage
}

type delta struct {
	Type, Text, Thinking, Signature string

	PartialJSON string `json:"partial_json"`
	StopReason  string `json:"stop_reason"`
}

type usage struct {
	Cost       json.RawMessage
	Input      int64 `json:"input_tokens"`
	CacheRead  int64 `json:"cache_read_input_tokens"`
	CacheWrite int64 `json:"cache_creation_input_tokens"`
	Written    struct {
		Hour int64 `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
	Output  int64 `json:"output_tokens"`
	Details struct {
		Thinking int64 `json:"thinking_tokens"`
	} `json:"output_tokens_details"`
}

// reader puts a reply together.
type reader struct {
	events *api.Events
	on     func(api.Delta)
	blocks map[int]*block // by their place in the reply
	order  []*block
	usage  *usage
	model  string // the server's name of it
	stop   string // the API's word
	over   bool

	lastText, lastThinking *block // that gave a piece
}

func (r *reader) take(data []byte) error {
	var kind struct{ Type string }
	if err := json.Unmarshal(data, &kind); err != nil {
		return r.events.Broken("the server sent an event that is not a JSON object")
	}
	switch kind.Type {
	case "message_stop":
		r.over = true
		return nil
	case "error":
		return r.events.Failure(data)
	case "message_start", "message_delta", "content_block_start", "content_block_delta", "content_block_stop":
	default: // a ping, or one that is newer than this code
		return nil
	}
	var e event
	if err := json.Unmarshal(data, &e); err != nil {
		return r.events.Broken("the server sent a " + kind.Type + " of an unknown form")
	}
	switch kind.Type {
	case "message_start":
		r.model, _ = e.Message.Model.(string)
		r.count(e.Message.Usage)
	case "message_delta":
		r.count(e.Usage)
		r.stop = cmp.Or(e.Delta.StopReason, r.stop)
	case "content_block_start":
		return r.start(e)
	default:
		b := r.blocks[e.Index]
		if b == nil {
			return r.events.Broken("the server sent a part of a block that never began")
		}
		if kind.Type == "content_block_stop" {
			b.closed = true
		} else {
			r.add(b, e.Delta)
		}
	}
	return nil
}

// count takes the usage so far. Each one replaces the numbers it has.
func (r *reader) count(raw json.RawMessage) {
	if len(raw) == 0 || string(raw) == "null" {
		return
	}
	if r.usage == nil {
		r.usage = &usage{}
	}
	_ = json.Unmarshal(raw, r.usage) // a count of an odd form is no reason to lose a reply
}

// block is one block of the reply.
type block struct {
	raw    orderedjson.Object // as it began
	begin  start
	pieces strings.Builder // of its text, its thinking or its arguments
	signed strings.Builder
	closed bool
	before *block // that had its place; nil if there was none
	whole  []byte // as it goes back
}

// start has the fields of a block that is only beginning.
type start struct {
	Type, Text, Thinking, ID, Name string
}

func (r *reader) start(e event) error {
	b := &block{}
	raw, err := orderedjson.ParseObject(e.Block)
	if err != nil || json.Unmarshal(e.Block, &b.begin) != nil {
		return r.events.Broken("the server began a block of an unknown form")
	}
	b.raw = raw
	// Not every server counts them, and then all have the same place. So one that
	// begins where another has ended is the next one.
	b.before = r.blocks[e.Index]
	if b.before != nil && !b.before.closed {
		return r.events.Broken("the server began a block in the place of one that had not ended")
	}
	r.blocks[e.Index] = b
	r.order = append(r.order, b)
	r.add(b, delta{Text: b.begin.Text, Thinking: b.begin.Thinking}) // some servers begin with the first piece
	return nil
}

func (r *reader) add(b *block, d delta) {
	switch b.begin.Type {
	case "text":
		b.pieces.WriteString(d.Text)
		if piece := apart(&r.lastText, b, d.Text); piece != "" {
			r.on(api.Delta{Text: piece})
		}
	case "thinking":
		b.pieces.WriteString(d.Thinking)
		b.signed.WriteString(d.Signature)
		if piece := apart(&r.lastThinking, b, d.Thinking); piece != "" {
			r.on(api.Delta{Thinking: piece})
		}
	case "tool_use":
		b.pieces.WriteString(d.PartialJSON)
	default: // it came whole
	}
}

const paragraph = "\n\n"

// apart puts a paragraph between the pieces of one block and the next, as
// join does for the whole.
func apart(last **block, b *block, piece string) string {
	if piece == "" {
		return ""
	}
	before := *last
	*last = b
	if before != nil && before != b {
		return paragraph + piece
	}
	return piece
}

func join(texts []string) string { return strings.Join(texts, paragraph) }

// part is the reply in words, and all that is kept of one that isn't
// complete.
func (r *reader) part() log.Reply {
	var texts, thinking []string
	for _, b := range r.order {
		switch s := b.pieces.String(); {
		case s == "":
		case b.begin.Type == "text":
			texts = append(texts, s)
		case b.begin.Type == "thinking" && (b.closed || r.stop != ""):
			thinking = append(thinking, s)
		}
	}
	reply := log.Reply{Text: join(texts), Thinking: join(thinking)}
	if u := r.usage; u != nil {
		reply.Usage = &log.Usage{
			Input: u.Input, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite, CacheWriteHour: min(u.Written.Hour, u.CacheWrite),
			Output: u.Output, Thinking: u.Details.Thinking,
		}
		reply.Usage.ReadCost(u.Cost)
		reply.Usage.Model = r.model
	}
	return reply
}

// whole is the complete reply.
func (r *reader) whole() (log.Reply, error) {
	reply := r.part()
	raws := []orderedjson.Object{}
	seen := map[string]log.Call{} // by their ids; each call would be run
	for _, b := range r.order {
		// The API wants a call that never ended to be left out, and half
		// a thought has no signature.
		if !b.closed && b.begin.Type != "text" {
			reply.Half = reply.Half || b.begin.Type == "tool_use"
			continue
		}
		// It refuses a blank text, even its own.
		if b.begin.Type == "text" && strings.TrimSpace(b.pieces.String()) == "" {
			continue
		}
		raw, call, err := b.finish()
		if err != nil {
			return r.part(), err
		}
		if call != nil && call.ID != "" {
			if old, ok := seen[call.ID]; ok {
				if old.Tool != call.Tool || !bytes.Equal(old.Input, call.Input) {
					return r.part(), r.events.Broken("the server gave two calls the same id")
				}
				continue
			}
			seen[call.ID] = *call
		}
		if b.repeats(raw) {
			return r.part(), r.events.Broken("the server sent a block again")
		}
		raws = append(raws, raw)
		if call != nil {
			reply.Calls = append(reply.Calls, *call)
		}
	}
	reply.Stop = cmp.Or(stops[r.stop], log.StopEnd) // an unknown reason: it is over
	// Some compatible servers mix these two up.
	if reply.Stop == log.StopEnd || reply.Stop == log.StopToolUse {
		reply.Stop = log.StopEnd
		if len(reply.Calls) > 0 {
			reply.Stop = log.StopToolUse
		}
	}
	var err error
	reply.Raw, err = orderedjson.Encode(raws)
	return reply, err
}

// repeats says whether raw, which is b as it goes back, is the same as the block
// that had its place. Of a call without an id nobody can tell if it is meant twice,
// and the words of a text have been passed on.
func (b *block) repeats(raw orderedjson.Object) bool {
	b.whole, _ = orderedjson.Encode(raw) // if it can't be written, the reply can't be either
	return b.before != nil && bytes.Equal(b.before.whole, b.whole)
}

// finish gives a block as it has to go back, and the call if it is one.
func (b *block) finish() (orderedjson.Object, *log.Call, error) {
	switch b.begin.Type {
	case "text", "thinking": // which is also the name of the field
		text, err := orderedjson.Encode(b.pieces.String())
		if err != nil {
			return nil, nil, err
		}
		b.raw = b.raw.With(b.begin.Type, text)
		if b.signed.Len() == 0 {
			return b.raw, nil, nil
		}
		signature, err := orderedjson.Encode(b.signed.String())
		b.raw = b.raw.With("signature", signature)
		return b.raw, nil, err
	case "tool_use":
		input := cmp.Or(b.pieces.String(), string(b.raw.Get("input")), "{}") // some servers send it whole
		c := log.Call{ID: b.begin.ID, Tool: api.ToolName(b.begin.Name), Input: json.RawMessage(input)}
		if c.Tool != b.begin.Name {
			b.raw = b.raw.With("name", json.RawMessage(`"`+c.Tool+`"`))
		}
		if _, err := orderedjson.ParseObject([]byte(input)); err != nil {
			input = "{}" // the API takes nothing else, and c has what came
		}
		b.raw = b.raw.With("input", json.RawMessage(input))
		return b.raw, &c, nil
	default:
		return b.raw, nil, nil
	}
}
