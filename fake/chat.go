package fake

import (
	"cmp"
	"fmt"
	"maps"
	"net/http"
	"strings"
)

// chatStream plays one Reply as OpenAI's Chat Completions API. A reply is one
// message there: its texts are one, its calls stand behind them, and its thinking
// has the two fields that gateways have added.
type chatStream struct {
	events

	head   object // of every piece
	talk   *conversation
	newID  func(kind string) string
	texts  int
	thinks int
	calls  int
	output int // tokens
	signs  func()
}

func playChat(s *Server, e events, talk *conversation, gone <-chan struct{}, parts Reply, number, tokens int) {
	r := chatStream{events: e, talk: talk, newID: s.callID}
	r.head = object{"id": fmt.Sprintf("chatcmpl-%d", number), "object": "chat.completion.chunk", "created": 1, "model": talk.model}
	r.piece(object{"role": "assistant", "content": "", "refusal": nil}, "")
	var stop Stop
	thought := 0
	for _, part := range parts {
		switch p := part.(type) {
		case Text:
			r.text(string(p))
		case Thinking:
			r.thinking(string(p))
			thought += len(p)/4 + 1
		case Redacted:
			r.sign()
			r.detail(object{"type": "reasoning.encrypted", "data": talk.prefix.sign("")})
			r.thinks++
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
			r.data(object{"error": object{"code": p.Type, "message": p.Message, "param": nil}})
			return
		case Break:
			panic(http.ErrAbortHandler) // how a handler drops its connection
		}
	}
	r.sign()
	// This API has no reason of its own for a full window.
	reason := map[Stop]string{Length: "length", Window: "length", Refusal: "content_filter", ToolUse: "tool_calls", End: "stop"}[stop]
	if reason == "" {
		reason = "stop"
		if r.calls > 0 {
			reason = "tool_calls"
		}
	}
	r.piece(object{}, reason)
	if talk.wantsUsage {
		last := r.whole([]any{})
		last["usage"] = object{
			"prompt_tokens": tokens, "prompt_tokens_details": object{"cached_tokens": 0},
			"completion_tokens": r.output + 1, "completion_tokens_details": object{"reasoning_tokens": thought},
			"total_tokens": tokens + r.output + 1,
		}
		r.data(last)
	}
	r.done()
}

func (r *chatStream) whole(choices []any) object {
	all := object{"choices": choices}
	maps.Copy(all, r.head)
	return all
}

func (r *chatStream) piece(delta object, reason string) {
	choice := object{"index": 0, "delta": delta, "finish_reason": nil}
	if reason != "" {
		choice["finish_reason"] = reason
	}
	r.data(r.whole([]any{choice}))
}

func (r *chatStream) text(text string) {
	r.sign()
	if r.texts++; r.texts > 1 {
		r.piece(object{"content": "\n\n"}, "")
	}
	for _, piece := range pieces(text) {
		r.piece(object{"content": piece}, "")
	}
	r.output += len(text)/4 + 1
}

func (r *chatStream) detail(detail object) {
	detail["index"] = r.thinks
	r.piece(object{"reasoning_details": []any{detail}}, "")
}

// thinking gives the same words in both fields, as gateways do.
func (r *chatStream) thinking(text string) {
	r.sign()
	for _, piece := range pieces(text) {
		r.piece(object{"reasoning_content": piece, "reasoning_details": []any{
			object{"type": "reasoning.text", "index": r.thinks, "text": piece, "signature": nil},
		}}, "")
	}
	r.output += len(text)/4 + 1
	r.signs = func() {
		r.detail(object{"type": "reasoning.text", "signature": r.talk.prefix.sign(text)})
		r.thinks++
	}
}

// sign ends the thinking that is open. Like a block of the other APIs it is ended
// only before something else begins, or with the reply.
func (r *chatStream) sign() {
	if r.signs != nil {
		r.signs()
		r.signs = nil
	}
}

func (r *chatStream) call(name, arguments string) {
	r.sign()
	send := func(call object) {
		call["index"] = r.calls
		r.piece(object{"tool_calls": []any{call}}, "")
	}
	send(object{"id": r.newID("call"), "type": "function", "function": object{"name": name, "arguments": ""}})
	for _, piece := range pieces(arguments) {
		send(object{"function": object{"arguments": piece}})
	}
	r.calls++
	r.output += len(arguments)/4 + 1
}

// readDetails gives what a message says of its thinking in one text.
func readDetails(details []chatDetail) string {
	var all strings.Builder
	for _, d := range details {
		all.WriteString(d.Text)
	}
	return all.String()
}
