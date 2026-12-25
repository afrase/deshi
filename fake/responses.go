package fake

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
)

// writeCodedProblem writes a refusal in the form of OpenAI's two APIs.
func writeCodedProblem(w http.ResponseWriter, err error) {
	p := problemOf(err)
	inner := object{"message": p.message, "type": p.kind, "param": nil, "code": nil}
	if p.param != "" {
		inner["param"] = p.param
	}
	if p.code != "" {
		inner["code"] = p.code
	}
	writeJSON(w, p.status, object{"error": inner})
}

// responsesStream plays one Reply as OpenAI's Responses API.
type responsesStream struct {
	events

	talk     *conversation
	newID    func(kind string) string
	items    []json.RawMessage          // that are over
	end      func(status string) object // ends the open item and gives it whole; nil if none is open
	output   int                        // tokens
	thought  int                        // of those, the thinking
	reasoned string                     // the id of an item of reasoning that the next item belongs to
}

func playResponses(s *Server, e events, talk *conversation, gone <-chan struct{}, parts Reply, number, tokens int) {
	r := responsesStream{events: e, talk: talk, newID: s.callID}
	head := object{"id": fmt.Sprintf("resp_%d", number), "object": "response", "model": talk.model, "status": "in_progress", "output": []any{}}
	r.send("response.created", object{"response": head})
	r.send("response.in_progress", object{"response": head})
	var stop Stop
	for _, part := range parts {
		switch p := part.(type) {
		case Text:
			r.message(string(p))
		case Thinking:
			r.reasoning(string(p))
		case Redacted:
			r.reasoning("")
		case Command:
			input := object{"command": p.Command}
			if p.Wait > 0 {
				input["wait"] = p.Wait
			}
			r.call(cmp.Or(talk.tool, "none"), string(mustJSON(input)))
		case Arguments:
			r.call(cmp.Or(talk.tool, "none"), string(p))
		case Call:
			r.call(p.Tool, p.Arguments)
		case Stop:
			stop = p
		case Silence:
			select {
			case <-p:
			case <-gone:
				return
			}
		case StreamError:
			r.send("error", object{"code": p.Type, "message": p.Message, "param": nil})
			return
		case Break:
			panic(http.ErrAbortHandler) // how a handler drops its connection
		}
	}
	// This API has two ways to end early, and none for a full window alone.
	reason := map[Stop]string{Length: "max_output_tokens", Window: "max_output_tokens", Refusal: "content_filter"}[stop]
	status := "completed"
	if reason != "" {
		status = "incomplete"
	}
	r.endItem(status)
	head["status"], head["output"] = status, r.items
	if reason != "" {
		head["incomplete_details"] = object{"reason": reason}
	}
	head["usage"] = object{
		"input_tokens": tokens, "input_tokens_details": object{"cached_tokens": 0, "cache_write_tokens": 0},
		"output_tokens": r.output + 1, "output_tokens_details": object{"reasoning_tokens": r.thought},
		"total_tokens": tokens + r.output + 1,
	}
	r.send("response."+status, object{"response": head})
}

// begin opens an item. Like a block of the other API it is ended only before the
// next one begins, or with the reply.
func (r *responsesStream) begin(item object, end func(status string) object) {
	r.send("response.output_item.added", object{"output_index": len(r.items), "item": item})
	r.end = end
}

// endItem ends the open item. Only the last one of a reply can be incomplete.
func (r *responsesStream) endItem(status string) {
	if r.end == nil {
		return
	}
	item := r.end(status)
	whole := mustJSON(item)
	r.end = nil
	r.send("response.output_item.done", object{"output_index": len(r.items), "item": whole})
	r.items = append(r.items, whole)
	if r.reasoned != "" { // reasoning has a chain of its own
		return
	}
	// Arguments that are no object can't come back, only empty ones in their place.
	var input map[string]any
	if arguments, ok := item["arguments"].(string); ok && (json.Unmarshal([]byte(arguments), &input) != nil || input == nil) {
		item["arguments"] = "{}"
		whole = mustJSON(item)
	}
	r.talk.prefix.add("assistant", whole)
}

// id gives an item a name of its own. One that comes with reasoning has the name
// of that in it, and has to go back with it.
func (r *responsesStream) id(kind string) string {
	id := r.newID(kind)
	if r.reasoned != "" {
		id += "_with_" + r.reasoned
	}
	r.reasoned = ""
	return id
}

func (r *responsesStream) message(text string) {
	r.endItem("completed")
	id := r.id("msg")
	part := object{"type": "output_text", "text": "", "annotations": []any{}}
	r.begin(object{"type": "message", "id": id, "role": "assistant", "status": "in_progress", "content": []any{}}, func(status string) object {
		at := object{"item_id": id, "output_index": len(r.items), "content_index": 0}
		whole := object{"type": "output_text", "text": text, "annotations": []any{}}
		r.sendAt("response.output_text.done", at, "text", text)
		r.sendAt("response.content_part.done", at, "part", whole)
		return object{"type": "message", "id": id, "role": "assistant", "status": status, "phase": "commentary", "content": []any{whole}}
	})
	at := object{"item_id": id, "output_index": len(r.items), "content_index": 0}
	r.sendAt("response.content_part.added", at, "part", part)
	for _, piece := range pieces(text) {
		r.sendAt("response.output_text.delta", at, "delta", piece)
	}
	r.output += len(text)/4 + 1
}

// reasoning shows a summary if one was asked for, and gives the reasoning itself
// only to a client that says it wants it back.
func (r *responsesStream) reasoning(text string) {
	r.endItem("completed")
	r.output += len(text)/4 + 1
	r.thought += len(text)/4 + 1
	id := r.newID("rs")
	r.begin(object{"type": "reasoning", "id": id, "summary": []any{}}, func(string) object {
		r.reasoned = id
		item := object{"type": "reasoning", "id": id, "summary": []any{}}
		if r.talk.showsThinking && text != "" {
			item["summary"] = []any{object{"type": "summary_text", "text": text}}
		}
		if r.talk.wantsReasoning {
			item["encrypted_content"] = r.talk.prefix.sign("")
		}
		return item
	})
	if !r.talk.showsThinking || text == "" {
		return
	}
	at := object{"item_id": id, "output_index": len(r.items), "summary_index": 0}
	r.sendAt("response.reasoning_summary_part.added", at, "part", object{"type": "summary_text", "text": ""})
	for _, piece := range pieces(text) {
		r.sendAt("response.reasoning_summary_text.delta", at, "delta", piece)
	}
	r.sendAt("response.reasoning_summary_text.done", at, "text", text)
}

func (r *responsesStream) call(name, arguments string) {
	r.endItem("completed")
	id, call := r.id("fc"), r.newID("call")
	item := func(status, arguments string) object {
		return object{"type": "function_call", "id": id, "call_id": call, "name": name, "arguments": arguments, "status": status}
	}
	r.begin(item("in_progress", ""), func(status string) object { return item(status, arguments) })
	at := object{"item_id": id, "output_index": len(r.items)}
	for _, piece := range pieces(arguments) {
		r.sendAt("response.function_call_arguments.delta", at, "delta", piece)
	}
	r.output += len(arguments)/4 + 1
}

// sendAt sends an event of a part of an item.
func (r *responsesStream) sendAt(kind string, at object, name string, value any) {
	data := object{name: value}
	maps.Copy(data, at)
	r.send(kind, data)
}
