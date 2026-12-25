package fake

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
)

// messages answers POST /v1/messages.
func (s *Server) messages(w http.ResponseWriter, r *http.Request, number int, body []byte) {
	s.mu.Lock()
	limits, models := s.limits, s.models
	s.mu.Unlock()
	// Something in front of the real server says this, before it has read
	// the request.
	if limits.Bytes > 0 && len(body) > limits.Bytes {
		writeProblem(w, &problem{
			status: http.StatusRequestEntityTooLarge, kind: "request_too_large",
			message: "Request exceeds the maximum allowed number of bytes.",
		})
		return
	}
	c, err := checkMessages(r.Header, body, models)
	if err != nil {
		s.violation(number, err.Error())
		writeProblem(w, err)
		return
	}
	tokens := (len(body) - c.imageBytes) / 4
	if c.refusal != nil {
		if c.refuses == nil {
			writeProblem(w, c.refusal)
		} else {
			s.answer(w, r, number, tokens, c, c.refuses)
		}
		return
	}
	if err := limits.check(c, tokens); err != nil {
		writeProblem(w, err)
		return
	}
	step, ok := s.next()
	if !ok {
		err := invalid("the script has no step left")
		s.violation(number, err.Error())
		writeProblem(w, err)
		return
	}
	s.answer(w, r, number, tokens, c, step)
}

// answer plays a step.
func (s *Server) answer(w http.ResponseWriter, r *http.Request, number, tokens int, c *conversation, step Step) {
	switch step := step.(type) {
	case HTTPError:
		for name, values := range step.Header {
			w.Header()[http.CanonicalHeaderKey(name)] = values
		}
		w.WriteHeader(step.Status)
		_, _ = w.Write([]byte(step.Body)) // a client that went away is no matter
	case Reply:
		w.Header().Set("Content-Type", "text/event-stream")
		m := messagesStream{events: events{w}, talk: c, newID: s.callID, gone: r.Context().Done(), output: 1}
		m.play(step, number, tokens)
	}
}

func (l Limits) check(c *conversation, tokens int) error {
	p := problem{status: http.StatusBadRequest, kind: "invalid_request_error", code: l.Code}
	switch {
	case l.Tokens > 0 && tokens > l.Tokens:
		p.message = fmt.Sprintf("prompt is too long: %d tokens > %d maximum", tokens, l.Tokens)
	case l.Images > 0 && c.images > l.Images:
		p.message = fmt.Sprintf("messages: too many images: %d > %d maximum", c.images, l.Images)
	default:
		return nil
	}
	return &p
}

func writeProblem(w http.ResponseWriter, err error) {
	p, ok := errors.AsType[*problem](err)
	if !ok {
		p = &problem{http.StatusInternalServerError, "api_error", err.Error(), ""}
	}
	inner := object{"type": p.kind, "message": p.message}
	if p.code != "" {
		inner["details"] = object{"error_code": p.code}
	}
	writeJSON(w, p.status, object{"type": "error", "error": inner, "request_id": w.Header().Get("Request-Id")})
}

func writeJSON(w http.ResponseWriter, status int, body object) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(mustJSON(body))
}

type object map[string]any

// events writes server-sent events. A client that goes away is seen by the
// request's context, so a failed write is no matter.
type events struct{ w http.ResponseWriter }

func (e events) send(kind string, data object) {
	data["type"] = kind
	_, _ = fmt.Fprintf(e.w, "event: %s\ndata: %s\n\n", kind, mustJSON(data))
	_ = http.NewResponseController(e.w).Flush()
}

// messagesStream plays one Reply.
type messagesStream struct {
	events

	talk   *conversation
	newID  func() string
	gone   <-chan struct{}
	index  int
	end    func() // ends the open block; nil if none is open
	output int    // tokens
}

var messagesStops = map[Stop]string{
	End: "end_turn", ToolUse: "tool_use", Length: "max_tokens",
	Window: "model_context_window_exceeded", Refusal: "refusal",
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
			m.call(string(mustJSON(input)))
		case Arguments:
			end = ToolUse
			m.call(string(p))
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

func (m *messagesStream) call(arguments string) {
	name := cmp.Or(m.talk.tool, "none")
	block := object{"type": "tool_use", "id": m.newID(), "name": name, "input": object{}}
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

func mustJSON(v any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err) // the values are made here
	}
	return data
}

// pieces cuts text into the few characters that come at a time.
func pieces(text string) []string {
	var out []string
	for piece := range slices.Chunk([]rune(text), 7) {
		out = append(out, string(piece))
	}
	return out
}

// listMessagesModels answers GET /v1/models, a page at a time.
func (s *Server) listMessagesModels(w http.ResponseWriter, r *http.Request, number int) {
	s.mu.Lock()
	models := s.models
	s.mu.Unlock()
	if err := checkMessagesHeader(r.Header); err != nil {
		s.violation(number, err.Error())
		writeProblem(w, err)
		return
	}
	if models == nil {
		writeProblem(w, &problem{http.StatusNotFound, "not_found_error", "Not found", ""})
		return
	}
	page, more := pageOf(models, r.URL.Query())
	data := []object{}
	for _, m := range page {
		data = append(data, messagesModel(m))
	}
	list := object{"data": data, "has_more": more, "first_id": nil, "last_id": nil}
	if len(page) > 0 {
		list["first_id"], list["last_id"] = page[0].ID, page[len(page)-1].ID
	}
	writeJSON(w, http.StatusOK, list)
}

func pageOf(models []Model, query url.Values) (page []Model, more bool) {
	if after := query.Get("after_id"); after != "" {
		i := slices.IndexFunc(models, func(m Model) bool { return m.ID == after })
		models = models[i+1:]
	}
	limit, err := strconv.Atoi(query.Get("limit"))
	if err != nil || limit < 1 {
		limit = 20
	}
	return models[:min(limit, len(models))], len(models) > limit
}

func messagesModel(m Model) object {
	if m.Silent {
		return object{"type": "model", "id": m.ID, "display_name": cmp.Or(m.Name, m.ID)}
	}
	effort := object{"supported": len(m.Efforts) > 0}
	for _, e := range []string{"low", "medium", "high", "xhigh", "max"} {
		effort[e] = object{"supported": slices.Contains(m.Efforts, e)}
	}
	out := object{
		"type": "model", "id": m.ID, "display_name": cmp.Or(m.Name, m.ID), "max_input_tokens": nil, "max_tokens": nil,
		"capabilities": object{
			"effort": effort,
			"thinking": object{
				"supported": m.Adaptive,
				"types":     object{"adaptive": object{"supported": m.Adaptive}},
			},
		},
	}
	if m.Window > 0 {
		out["max_input_tokens"] = m.Window
	}
	if m.Output > 0 {
		out["max_tokens"] = m.Output
	}
	return out
}
