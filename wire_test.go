package deshi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// A bare client for the fake server, so that tests can play whole chats
// against its checks.

type object map[string]any

// pieces gives a request's blocks as a server would see them, each with
// its role. Requests are compared by them, since two of the user's
// messages in a row are one.
func pieces(req view.Request) []string {
	var out []string
	for _, m := range wireMessages(req) {
		for _, block := range m["content"].([]any) {
			out = append(out, m["role"].(string)+" "+encode(block))
		}
	}
	return out
}

func wireMessages(req view.Request) []object {
	var messages []object
	for _, m := range req.Messages {
		role, content := "user", userBlocks(m)
		if m.Reply != nil {
			role, content = "assistant", replyBlocks(req.Tool.Name, *m.Reply)
		}
		messages = append(messages, object{"role": role, "content": content})
	}
	return messages
}

func userBlocks(m view.Message) []any {
	var blocks []any
	for _, r := range m.Results {
		blocks = append(blocks, object{"type": "tool_result", "tool_use_id": r.ID, "content": r.Text})
	}
	for _, p := range m.Parts {
		if p.Image == nil {
			blocks = append(blocks, object{"type": "text", "text": p.Text})
			continue
		}
		data := base64.StdEncoding.EncodeToString([]byte(p.Image.File))
		source := object{"type": "base64", "media_type": p.Image.Type, "data": data}
		blocks = append(blocks, object{"type": "image", "source": source})
	}
	return blocks
}

func replyBlocks(tool string, r view.Reply) []any {
	var blocks []any
	if r.Raw != nil {
		var raws []json.RawMessage
		if err := json.Unmarshal(r.Raw, &raws); err != nil {
			panic(err)
		}
		for _, raw := range raws {
			if !r.NoReasoning || !bytes.Contains(raw, []byte(`"type":"thinking"`)) {
				blocks = append(blocks, raw)
			}
		}
		return blocks
	}
	if r.Text != "" {
		blocks = append(blocks, object{"type": "text", "text": r.Text})
	}
	for _, c := range r.Calls {
		input := object{"command": c.Command}
		if c.Bad {
			input = object{}
		}
		blocks = append(blocks, object{"type": "tool_use", "id": c.ID, "name": tool, "input": input})
	}
	return blocks
}

func encode(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(data)
}

var errBroken = errors.New("the stream broke")

// call sends a request and reads the reply. With errBroken it gives what
// had come by then.
func call(t *testing.T, server *fake.Server, model string, req view.Request) (log.Reply, error) {
	t.Helper()
	body := encode(object{
		"model": model, "max_tokens": 1000, "stream": true, "system": req.System, "messages": wireMessages(req),
		"thinking": object{"type": "adaptive", "display": "summarized"},
		"tools":    []any{object{"name": req.Tool.Name, "input_schema": req.Tool.Schema}},
	})
	r := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
	r.Header.Set("X-Api-Key", "k")
	r.Header.Set("Anthropic-Version", "2026-10-21")
	w := httptest.NewRecorder()
	func() {
		defer func() {
			if p := recover(); p != nil && p != http.ErrAbortHandler { //nolint:errorlint // a panic's value, not an error
				panic(p)
			}
		}()
		server.ServeHTTP(w, r)
	}()
	if v := server.Violations(); v != nil {
		t.Fatalf("the server found: %q\nin %s", v, body)
	}
	if w.Code != http.StatusOK {
		return log.Reply{}, errors.New(w.Body.String())
	}
	return readStream(w.Body.String())
}

// readStream joins the deltas of a stream.
func readStream(stream string) (log.Reply, error) {
	type block struct {
		Type      string          `json:"type"`
		Text      *string         `json:"text,omitempty"`
		Thinking  *string         `json:"thinking,omitempty"`
		Signature *string         `json:"signature,omitempty"`
		ID        string          `json:"id,omitempty"`
		Name      string          `json:"name,omitempty"`
		Input     json.RawMessage `json:"input,omitempty"`
	}
	stops := map[string]string{
		"end_turn": log.StopEnd, "tool_use": log.StopToolUse, "max_tokens": log.StopLength, "refusal": log.StopRefusal,
	}
	var reply log.Reply
	var blocks []*block
	input := ""
	for line := range strings.Lines(stream) {
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		var e struct {
			Type  string
			Block *block `json:"content_block"`
			Delta struct {
				Text, Thinking, Signature string
				PartialJSON               string `json:"partial_json"`
				StopReason                string `json:"stop_reason"`
			}
		}
		if err := json.Unmarshal([]byte(data), &e); err != nil {
			return reply, err
		}
		switch e.Type {
		case "content_block_start":
			blocks = append(blocks, e.Block)
			input = ""
		case "content_block_delta":
			b := blocks[len(blocks)-1]
			switch b.Type {
			case "text":
				*b.Text += e.Delta.Text
				reply.Text += e.Delta.Text
			case "thinking":
				*b.Thinking += e.Delta.Thinking
				*b.Signature += e.Delta.Signature
				reply.Thinking += e.Delta.Thinking
			default:
				input += e.Delta.PartialJSON
			}
		case "content_block_stop":
			if b := blocks[len(blocks)-1]; b.Type == "tool_use" {
				c := log.Call{ID: b.ID}
				var arguments struct{ Command string }
				if json.Unmarshal([]byte(input), &arguments) == nil {
					c.Command, b.Input = arguments.Command, json.RawMessage(input)
				} else {
					c.Bad = input
				}
				reply.Calls = append(reply.Calls, c)
			}
		case "message_delta":
			reply.Stop = stops[e.Delta.StopReason]
		}
	}
	if reply.Stop == "" {
		return reply, errBroken
	}
	reply.Raw = json.RawMessage(encode(blocks))
	return reply, nil
}
