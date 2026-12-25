package fake

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
)

func writeProblem(w http.ResponseWriter, err error) {
	p := problemOf(err)
	inner := object{"type": p.kind, "message": p.message}
	if p.code != "" {
		inner["details"] = object{"error_code": p.code}
	}
	writeJSON(w, p.status, object{"type": "error", "error": inner, "request_id": w.Header().Get("Request-Id")})
}

// messagesStream plays one Reply.
type messagesStream struct {
	events

	talk   *conversation
	newID  func(kind string) string
	gone   <-chan struct{}
	index  int
	end    func() // ends the open block; nil if none is open
	output int    // tokens
}

var messagesStops = map[Stop]string{
	End: "end_turn", ToolUse: "tool_use", Length: "max_tokens",
	Window: "model_context_window_exceeded", Refusal: "refusal",
}

func playMessages(s *Server, e events, talk *conversation, gone <-chan struct{}, parts Reply, number, tokens int) {
	m := messagesStream{events: e, talk: talk, newID: s.callID, gone: gone, output: 1}
	m.play(parts, number, tokens)
}

func (m *messagesStream) play(parts Reply, number, tokens int) {
	m.send("message_start", object{"message": object{
		"id": fmt.Sprintf("msg_%d", number), "type": "message", "role": "assistant", "model": m.talk.model,
		"content": []any{}, "stop_reason": nil, "stop_sequence": nil,
		"usage": object{
			"input_tokens": tokens, "cache_read_input_tokens": 0,
			"cache_creation_input_tokens": 0, "output_tokens": m.output,
		},
	}})
	m.send("ping", object{})
	var stop Stop
	end := End // without a Stop
	for _, part := range parts {
		switch p := part.(type) {
		case Text:
			m.text(string(p))
		case Thinking:
			m.thinking(string(p))
		case Redacted:
			m.endBlock() // it is a part of what is signed
			m.begin(object{"type": "redacted_thinking", "data": m.talk.prefix.sign("")}, func() {})
		case Command:
			input := object{"command": p.Command}
			if p.Wait > 0 {
				input["wait"] = p.Wait
			}
			end = ToolUse
			m.call(cmp.Or(m.talk.tool, "none"), string(mustJSON(input)))
		case Arguments:
			end = ToolUse
			m.call(cmp.Or(m.talk.tool, "none"), string(p))
		case Call:
			end = ToolUse
			m.call(p.Tool, p.Arguments)
		case Stop:
			stop = p
		case Silence:
			select {
			case <-p:
			case <-m.gone:
				return
			}
		case StreamError:
			m.send("error", object{"error": object{"type": p.Type, "message": p.Message}})
			return
		case Break:
			panic(http.ErrAbortHandler) // how a handler drops its connection
		}
	}
	m.endBlock()
	m.send("message_delta", object{
		"delta": object{"stop_reason": messagesStops[cmp.Or(stop, end)], "stop_sequence": nil},
		"usage": object{"output_tokens": m.output},
	})
	m.send("message_stop", object{})
}

// begin opens a block. It is ended only when the next one begins, so that
// what breaks a stream does so inside a block.
func (m *messagesStream) begin(block object, end func()) {
	m.endBlock()
	m.send("content_block_start", object{"index": m.index, "content_block": block})
	m.end = end
}

func (m *messagesStream) endBlock() {
	if m.end == nil {
		return
	}
	m.end()
	m.send("content_block_stop", object{"index": m.index})
	m.index++
	m.end = nil
}

func (m *messagesStream) delta(delta object) {
	m.send("content_block_delta", object{"index": m.index, "delta": delta})
}

func (m *messagesStream) text(text string) {
	m.begin(object{"type": "text", "text": ""}, func() {
		m.talk.prefix.add("assistant", mustJSON(object{"type": "text", "text": text}))
	})
	for _, piece := range pieces(text) {
		m.delta(object{"type": "text_delta", "text": piece})
	}
	m.output += len(text)/4 + 1
}

func (m *messagesStream) thinking(text string) {
	m.output += len(text)/4 + 1
	if !m.talk.showsThinking {
		text = ""
	}
	m.begin(object{"type": "thinking", "thinking": "", "signature": ""}, func() {
		m.delta(object{"type": "signature_delta", "signature": m.talk.prefix.sign(text)})
	})
	for _, piece := range append(pieces(text), "") { // a real one sends empty ones too
		m.delta(object{"type": "thinking_delta", "thinking": piece})
	}
}

func (m *messagesStream) call(name, arguments string) {
	block := object{"type": "tool_use", "id": m.newID("toolu"), "name": name, "input": object{}}
	m.begin(block, func() {
		// What is no object comes back as an empty one.
		var input map[string]any
		if json.Unmarshal([]byte(arguments), &input) == nil && input != nil {
			block["input"] = json.RawMessage(arguments)
		}
		m.talk.prefix.add("assistant", mustJSON(block))
	})
	for _, piece := range pieces(arguments) {
		m.delta(object{"type": "input_json_delta", "partial_json": piece})
	}
	m.output += len(arguments)/4 + 1
}
