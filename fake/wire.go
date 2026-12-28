package fake

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"
)

// wire is an API as the server speaks it.
type wire struct {
	name   string // the end of its path
	check  func(header http.Header, body []byte, models []Model) (*conversation, error)
	refuse func(w http.ResponseWriter, err error)
	play   func(s *Server, e events, talk *conversation, gone <-chan struct{}, parts Reply, number, tokens int)
	lacks  func(field string) error // what it says of a field that it doesn't know
}

func wireOf(address string) *wire {
	switch path.Base(address) {
	case "completions":
		return &wire{"chat/completions", checkChat, writeCodedProblem, playChat, unknownParameter}
	case "messages":
		return &wire{"messages", checkMessages, writeProblem, playMessages, func(field string) error {
			return invalid("%s: Extra inputs are not permitted", field)
		}}
	case "responses":
		return &wire{"responses", checkResponses, writeCodedProblem, playResponses, unknownParameter}
	default:
		return nil
	}
}

// converse answers a request for a reply.
func (s *Server) converse(w http.ResponseWriter, r *http.Request, number int, body []byte, api *wire) {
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
	model := modelIn(body, models)
	if model.APIs != nil && !slices.Contains(model.APIs, api.name) {
		if model.Elsewhere != nil {
			s.answer(w, r, number, 0, &conversation{prefix: newPrefix(nil, nil)}, api, model.Elsewhere)
			return
		}
		api.refuse(w, noSuchModel(model.ID))
		return
	}
	body, lacked := model.without(body)
	c, err := api.check(r.Header, body, models)
	if err != nil {
		s.violation(number, err.Error())
		api.refuse(w, err)
		return
	}
	if lacked != "" {
		c.refusal, c.refuses = api.lacks(lacked), model.Refuses
	}
	tokens := (len(body) - c.imageBytes) / 4
	if c.refusal != nil {
		if c.refuses == nil {
			api.refuse(w, c.refusal)
		} else {
			s.answer(w, r, number, tokens, c, api, c.refuses)
		}
		return
	}
	if err := limits.check(c, tokens); err != nil {
		api.refuse(w, err)
		return
	}
	c.model = cmp.Or(model.Serves, c.model)
	step, ok := s.next()
	if !ok {
		err := invalid("the script has no step left")
		s.violation(number, err.Error())
		api.refuse(w, err)
		return
	}
	s.answer(w, r, number, tokens, c, api, step)
}

// modelIn gives the entry of the model that a request names.
func modelIn(body []byte, models []Model) Model {
	var b struct{ Model string }
	_ = json.Unmarshal(body, &b) // the check says what is wrong
	i := slices.IndexFunc(models, func(m Model) bool { return m.ID == b.Model })
	if i < 0 {
		return Model{}
	}
	return models[i]
}

// without gives a body without the fields that the model lacks, and the first of
// them that it had. So a refused request is still checked as a whole.
func (m Model) without(body []byte) (rest []byte, lacked string) {
	for _, field := range m.Lacks {
		var fields map[string]json.RawMessage
		if json.Unmarshal(body, &fields) != nil {
			return body, lacked
		}
		name, inner, nested := strings.Cut(field, ".")
		value, had := fields[name]
		delete(fields, name)
		if nested && had {
			var object map[string]json.RawMessage
			_ = json.Unmarshal(value, &object) // else it hasn't the field
			_, had = object[inner]
			delete(object, inner)
			fields[name] = mustJSON(object)
		}
		if had {
			body = mustJSON(fields)
			if lacked == "" {
				lacked = field
			}
		}
	}
	return body, lacked
}

func noSuchModel(id string) error {
	return &problem{
		status: http.StatusNotFound, kind: "not_found_error", code: "model_not_found", param: "model",
		message: fmt.Sprintf("The model %q does not exist or you do not have access to it.", id),
	}
}

// answer plays a step.
func (s *Server) answer(w http.ResponseWriter, r *http.Request, number, tokens int, c *conversation, api *wire, step Step) {
	switch step := step.(type) {
	case HTTPError:
		for name, values := range step.Header {
			w.Header()[http.CanonicalHeaderKey(name)] = values
		}
		w.WriteHeader(step.Status)
		_, _ = w.Write([]byte(step.Body)) // a client that went away is no matter
	case Reply:
		w.Header().Set("Content-Type", "text/event-stream")
		api.play(s, events{w}, c, r.Context().Done(), step, number, tokens)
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

func problemOf(err error) *problem {
	if p, ok := errors.AsType[*problem](err); ok {
		return p
	}
	return &problem{status: http.StatusInternalServerError, kind: "api_error", message: err.Error()}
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

// data sends an event without a name, as Chat Completions does.
func (e events) data(data object) {
	_, _ = fmt.Fprintf(e.w, "data: %s\n\n", mustJSON(data))
	_ = http.NewResponseController(e.w).Flush()
}

func (e events) done() { _, _ = fmt.Fprint(e.w, "data: [DONE]\n\n") }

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
