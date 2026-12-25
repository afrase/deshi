package fake

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// chatBody has the fields that may be sent. cache_control is of gateways that hand
// the request on to another API.
type chatBody struct {
	Model         string `json:"model"`
	Stream        bool   `json:"stream"`
	StreamOptions struct {
		Usage bool `json:"include_usage"`
	} `json:"stream_options"`
	Store        *bool             `json:"store"`
	MaxOutput    int64             `json:"max_completion_tokens"`
	MaxTokens    int64             `json:"max_tokens"` // its older name
	Effort       string            `json:"reasoning_effort"`
	CacheKey     string            `json:"prompt_cache_key"`
	CacheControl json.RawMessage   `json:"cache_control"`
	Metadata     json.RawMessage   `json:"metadata"`
	Tools        []json.RawMessage `json:"tools"`
	ToolChoice   string            `json:"tool_choice"`
	Messages     []json.RawMessage `json:"messages"`
}

// chatMessage has the fields of the messages of all roles, and the two of gateways
// for the model's thinking.
type chatMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
	CallID  string          `json:"tool_call_id"`
	Calls   []struct {
		ID       string `json:"id"`
		Type     string `json:"type"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	} `json:"tool_calls"`
	Reasoning *string      `json:"reasoning_content"`
	Details   []chatDetail `json:"reasoning_details"`
}

type chatDetail struct {
	Type      string `json:"type"`
	Index     int    `json:"index"`
	Text      string `json:"text"`
	Signature string `json:"signature"`
	Data      string `json:"data"`
}

type chatPart struct {
	Type  string `json:"type"`
	Text  string `json:"text"`
	Image struct {
		URL string `json:"url"`
	} `json:"image_url"`
}

// strictly is strict with the refusals of OpenAI's APIs. at is what is read, "" for
// the whole body.
func strictly(at string, raw json.RawMessage, v any) error {
	err := strict(raw, v)
	if err == nil {
		return nil
	}
	if field, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
		return unknownParameter(strings.TrimPrefix(at+"."+strings.Trim(field, `"`), "."))
	}
	return coded("invalid_type", at, "%s: %v", at, err)
}

func checkChat(_ http.Header, body []byte, models []Model) (*conversation, error) {
	var b chatBody
	if err := strictly("", body, &b); err != nil {
		return nil, err
	}
	switch {
	case b.Model == "":
		return nil, coded("missing_required_parameter", "model", "Missing required parameter: 'model'.")
	case !b.Stream:
		return nil, coded("", "stream", "this server only streams")
	case b.Store != nil && *b.Store:
		return nil, coded("", "store", "this server keeps nothing, so 'store' can't be true")
	case b.ToolChoice != "" && b.ToolChoice != "auto" && b.ToolChoice != "none":
		return nil, coded("invalid_value", "tool_choice", "Invalid value: '%s'.", b.ToolChoice)
	case b.ToolChoice != "" && b.Tools == nil:
		return nil, coded("", "tool_choice", "'tool_choice' is only allowed when 'tools' are specified.")
	}
	if err := checkTyped("cache_control", b.CacheControl, "ephemeral"); err != nil {
		return nil, err
	}
	tool, err := checkChatTools(b.Tools)
	if err != nil {
		return nil, err
	}
	c := &conversation{
		prefix: newPrefix(mustJSON(b.Model), mustJSON(b.Tools)), model: b.Model, tool: tool, calls: map[string]bool{},
		wantsUsage: b.StreamOptions.Usage,
	}
	if m := modelIn(body, models); m.ID != "" {
		if c.refusal, c.refuses = m.takesEffort("reasoning_effort", b.Effort), m.Refuses; c.refusal != nil && !m.Silent {
			return nil, c.refusal
		}
		if longest := max(b.MaxOutput, b.MaxTokens); m.Output > 0 && longest > m.Output {
			return nil, coded("integer_above_max_value", "max_completion_tokens", "max_completion_tokens is too large: %d.", longest)
		}
	}
	last := ""
	for i, raw := range b.Messages {
		if last, err = c.chatMessage(i, last, raw); err != nil {
			return nil, err
		}
	}
	if last != "user" && last != "tool" {
		return nil, invalid("messages: the last one is of the role %q, so there is nothing to answer", last)
	}
	if err := c.whole(); err != nil {
		return nil, err
	}
	return c, nil
}

// checkChatTools gives the name of the first tool, "" if there is none.
func checkChatTools(raws []json.RawMessage) (first string, err error) {
	if raws != nil && len(raws) == 0 {
		return "", coded("empty_array", "tools", "Invalid 'tools': empty array.")
	}
	names := map[string]bool{}
	for i, raw := range raws {
		at := fmt.Sprintf("tools[%d]", i)
		var t struct {
			Type     string `json:"type"`
			Function struct {
				Name        string          `json:"name"`
				Description string          `json:"description"`
				Parameters  json.RawMessage `json:"parameters"`
				Strict      bool            `json:"strict"`
			} `json:"function"`
		}
		if err := strictly(at, raw, &t); err != nil {
			return "", err
		}
		var schema struct{ Type string }
		_ = json.Unmarshal(t.Function.Parameters, &schema) // then it has no type
		switch name := t.Function.Name; {
		case t.Type != "function" || !callID.MatchString(name) || schema.Type != "object":
			return "", coded("invalid_function_parameters", at, "%s: it needs a name and parameters of the type object", at)
		case t.Function.Strict:
			return "", coded("invalid_function_schema", at, "%s: a strict schema has to require every property", at)
		case names[name]:
			return "", invalid("%s: the names of tools must be unique", at)
		case first == "":
			first = name
		}
		names[t.Function.Name] = true
	}
	return first, nil
}

// chatMessage checks one message and gives its role. A real server also takes two
// of the user's in a row, but the templates of some models don't.
func (c *conversation) chatMessage(i int, before string, raw json.RawMessage) (role string, err error) {
	at := fmt.Sprintf("messages[%d]", i)
	var m chatMessage
	if err := strictly(at, raw, &m); err != nil {
		return "", err
	}
	after := map[string][]string{"system": {""}, "user": {"system", "assistant", "tool"}, "assistant": {"user", "tool"}, "tool": {"assistant", "tool"}}
	switch {
	case !slices.Contains(after[m.Role], before):
		return "", coded("invalid_value", at+".role", "%s: a message of the role '%s' can't stand after '%s'", at, m.Role, before)
	case m.Role != "tool" && m.CallID != "" || m.Role != "assistant" && (m.Calls != nil || m.Reasoning != nil || m.Details != nil):
		return "", coded("invalid_value", at, "%s: a field is not of the role '%s'", at, m.Role)
	case m.Role != "tool":
		if err := c.whole(); err != nil {
			return "", err
		}
	}
	switch m.Role {
	case "assistant":
		err = c.chatReply(at, m)
	case "tool":
		var text string
		if json.Unmarshal(m.Content, &text) != nil || string(m.Content) == "null" {
			return "", coded("invalid_type", at+".content", "Invalid type for '%s.content': expected a string.", at)
		}
		if !c.calls[m.CallID] {
			return "", coded("", at, "%s: no call waits for a result with the id %s.", at, m.CallID)
		}
		c.calls[m.CallID] = false
	default:
		err = c.chatContent(at+".content", m.Content, m.Role == "user")
	}
	c.prefix.add(m.Role, mustJSON([]any{m.Content, m.CallID, m.Calls}))
	return m.Role, err
}

func (c *conversation) chatContent(at string, raw json.RawMessage, images bool) error {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		if strings.TrimSpace(text) == "" { // null is that too
			return invalid("%s: this server takes no empty text", at) // some do
		}
		return nil
	}
	var parts []json.RawMessage
	if err := json.Unmarshal(raw, &parts); err != nil || len(parts) == 0 {
		return coded("invalid_type", at, "%s: it has to be a text or a list", at)
	}
	for j, raw := range parts {
		at := fmt.Sprintf("%s[%d]", at, j)
		var p chatPart
		if err := strictly(at, raw, &p); err != nil {
			return err
		}
		switch {
		case p.Type == "image_url" && images:
			if err := c.dataURL(at+".image_url", p.Image.URL); err != nil {
				return err
			}
		case p.Type != "text":
			return coded("invalid_value", at, "Invalid value: '%s'.", p.Type)
		case strings.TrimSpace(p.Text) == "":
			return invalid("%s: this server takes no empty text", at)
		}
	}
	return nil
}

func (c *conversation) chatReply(at string, m chatMessage) error {
	if string(m.Content) != "null" || m.Calls == nil {
		if err := c.chatContent(at+".content", m.Content, false); err != nil {
			return err
		}
	}
	for _, d := range m.Details {
		var what string
		switch d.Type {
		case "reasoning.text":
			what = c.prefix.verify(d.Text, d.Signature)
		case "reasoning.encrypted":
			what = c.prefix.verify("", d.Data)
		default:
			what = "unknown type " + d.Type
		}
		if what != "" {
			return invalid("%s.reasoning_details: %s", at, what)
		}
	}
	if m.Reasoning != nil && m.Details != nil && *m.Reasoning != readDetails(m.Details) {
		return invalid("%s.reasoning_content: it is not what the model thought", at)
	}
	for _, call := range m.Calls {
		if call.Type != "function" {
			return coded("invalid_value", at+".tool_calls", "%s: a call is of the type 'function'", at)
		}
		err := c.functionCall(at, responsesItem{CallID: call.ID, Name: call.Function.Name, Arguments: &call.Function.Arguments})
		if err != nil {
			return err
		}
	}
	return nil
}
