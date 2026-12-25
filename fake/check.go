package fake

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

// problem is a refusal. Each API has a form for it.
type problem struct {
	status        int
	kind, message string
	code, param   string // "" for none
}

func (p *problem) Error() string { return fmt.Sprintf("%d %s: %s", p.status, p.kind, p.message) }

func invalid(format string, args ...any) error {
	return &problem{status: http.StatusBadRequest, kind: "invalid_request_error", message: fmt.Sprintf(format, args...)}
}

// messagesBody has the fields that may be sent. All others are refused,
// among them temperature, top_p and top_k, as by the current version of
// the API.
type messagesBody struct {
	Model         string            `json:"model"`
	MaxTokens     int64             `json:"max_tokens"`
	Stream        bool              `json:"stream"`
	System        json.RawMessage   `json:"system"`
	Tools         json.RawMessage   `json:"tools"`
	ToolChoice    json.RawMessage   `json:"tool_choice"`
	Messages      []messagesMessage `json:"messages"`
	Thinking      messagesThinking  `json:"thinking"`
	OutputConfig  messagesOutput    `json:"output_config"`
	CacheControl  json.RawMessage   `json:"cache_control"`
	Metadata      json.RawMessage   `json:"metadata"`
	ServiceTier   string            `json:"service_tier"`
	StopSequences []string          `json:"stop_sequences"`
}

type messagesThinking struct {
	Type    string `json:"type"`
	Display string `json:"display"`
}

type messagesOutput struct {
	Effort string `json:"effort"`
}

type messagesMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

// messagesBlock has the fields of all kinds of block.
type messagesBlock struct {
	Type         string          `json:"type"`
	CacheControl json.RawMessage `json:"cache_control"`
	Text         string          `json:"text"`
	Citations    json.RawMessage `json:"citations"`
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Input        json.RawMessage `json:"input"`
	Caller       json.RawMessage `json:"caller"`
	ToolUseID    string          `json:"tool_use_id"`
	Content      json.RawMessage `json:"content"`
	IsError      bool            `json:"is_error"`
	Thinking     string          `json:"thinking"`
	Signature    string          `json:"signature"`
	Data         string          `json:"data"`
	Source       struct {
		Type      string `json:"type"`
		MediaType string `json:"media_type"`
		Data      string `json:"data"`
	} `json:"source"`
}

// conversation is a request that was found good.
type conversation struct {
	prefix        *prefix
	model, tool   string // the first tool; "" for none
	showsThinking bool
	images        int
	imageBytes    int

	wantsReasoning bool   // in a form that can come back
	wantsUsage     bool   // in the last piece of a reply, where it isn't always
	needs          string // an item of reasoning that waits for the one it belongs to

	calls map[string]bool // every id of a call; true while it has no result

	refusal error // a silent model doesn't take a field of it
	refuses Step  // what to answer then; nil: the refusal
}

func checkMessagesHeader(header http.Header) error {
	if header.Get("Anthropic-Version") == "" {
		return invalid("anthropic-version: header is required")
	}
	return nil
}

// checkKey checks that there is a key, in the one header that has it if the
// server says which.
func checkKey(header http.Header, name string) error {
	if name == "" && header.Get("X-Api-Key") == "" && header.Get("Authorization") == "" || name != "" && header.Get(name) == "" {
		return &problem{status: http.StatusUnauthorized, kind: "authentication_error", message: "a key is required"}
	}
	return nil
}

// checkSession checks the header that says which chat a request is of, "" for
// none.
func checkSession(r *http.Request, name string) error {
	sent := name != "" && r.Header.Get(name) != ""
	switch {
	case name == "" || sent == (r.Method == http.MethodPost):
		return nil
	case sent:
		return invalid("%s: this request is of no chat", name)
	default:
		return invalid("%s: header is required", name)
	}
}

// checkMessages checks a whole request. Of a model in the list it also
// knows what the model takes.
func checkMessages(header http.Header, body []byte, models []Model) (*conversation, error) {
	if err := checkMessagesHeader(header); err != nil {
		return nil, err
	}
	var b messagesBody
	if err := strict(body, &b); err != nil {
		return nil, invalid("%v", err)
	}
	switch {
	case b.Model == "":
		return nil, invalid("model: Field required")
	case b.MaxTokens < 1:
		return nil, invalid("max_tokens: Field required")
	case !b.Stream:
		return nil, invalid("stream: this server only streams")
	case len(b.Messages) == 0:
		return nil, invalid("messages: at least one message is required")
	}
	if err := checkOptions(&b, models); err != nil {
		return nil, err
	}
	tool, err := checkTools(b.Tools)
	if err != nil {
		return nil, err
	}
	c := &conversation{
		prefix: newPrefix(b.System, b.Tools), model: b.Model, tool: tool,
		showsThinking: b.Thinking.Display == "summarized", calls: map[string]bool{},
	}
	if i := slices.IndexFunc(models, func(m Model) bool { return m.ID == b.Model }); i >= 0 {
		c.refusal, c.refuses = models[i].takes(&b), models[i].Refuses
	}
	for i, m := range b.Messages {
		if err := c.message(i, m); err != nil {
			return nil, err
		}
	}
	if b.Messages[len(b.Messages)-1].Role != "user" {
		return nil, invalid("This model does not support assistant message prefill. The conversation must end with a user message.")
	}
	return c, nil
}

// message checks one message. A real server also takes two of the same
// role in a row and joins them, but some compatible ones don't, so it
// counts as wrong here.
func (c *conversation) message(i int, m messagesMessage) error {
	if want := []string{"user", "assistant"}[i%2]; m.Role != want {
		return invalid("messages.%d: the role is %q, but the roles must alternate and begin with the user's", i, m.Role)
	}
	raws, err := blocksOf(m.Content)
	if err != nil {
		return invalid("messages.%d.content: %v", i, err)
	}
	if len(raws) == 0 {
		return invalid("messages.%d: all messages must have non-empty content", i)
	}
	resultsOver := false
	for j, raw := range raws {
		at := fmt.Sprintf("messages.%d.content.%d", i, j)
		var b messagesBlock
		if err := strict(raw, &b); err != nil {
			return invalid("%s: %v", at, err)
		}
		if b.Type == "tool_result" && resultsOver {
			return invalid("%s: `tool_result` blocks must come before all other content", at)
		}
		resultsOver = resultsOver || b.Type != "tool_result"
		if err := c.block(at, m.Role, b); err != nil {
			return err
		}
		if b.Type != "thinking" && b.Type != "redacted_thinking" {
			c.prefix.add(m.Role, raw)
		}
	}
	if m.Role == "user" {
		return c.answered(i)
	}
	return nil
}

func (c *conversation) block(at, role string, b messagesBlock) error {
	allowed := []string{"text", "image", "tool_result"}
	if role == "assistant" {
		allowed = []string{"text", "tool_use", "thinking", "redacted_thinking"}
	}
	if !slices.Contains(allowed, b.Type) {
		return invalid("%s: a %q block can't be in a message of the role %q", at, b.Type, role)
	}
	switch b.Type {
	case "text":
		if strings.TrimSpace(b.Text) == "" {
			return invalid("%s: text content blocks must contain non-whitespace text", at)
		}
	case "image":
		return c.image(at, b)
	case "thinking":
		if what := c.prefix.verify(b.Thinking, b.Signature); what != "" {
			return invalid("%s: %s", at, what)
		}
	case "redacted_thinking":
		if what := c.prefix.verify("", b.Data); what != "" {
			return invalid("%s: %s", at, what)
		}
	case "tool_use":
		return c.call(at, b)
	case "tool_result":
		return c.result(at, b)
	}
	return nil
}

func (c *conversation) image(at string, b messagesBlock) error {
	_, err := base64.StdEncoding.DecodeString(b.Source.Data)
	if err != nil || b.Source.Type != "base64" || b.Source.MediaType == "" || b.Source.Data == "" {
		return invalid("%s.source: an image needs base64 data and its media type", at)
	}
	c.images++
	c.imageBytes += len(b.Source.Data)
	return nil
}

var callID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func (c *conversation) call(at string, b messagesBlock) error {
	if !callID.MatchString(b.ID) {
		return invalid("%s.id: String should match pattern '^[a-zA-Z0-9_-]+$' and have at most 64 characters", at)
	}
	if _, ok := c.calls[b.ID]; ok {
		return invalid("%s: `tool_use` ids must be unique", at)
	}
	if !callID.MatchString(b.Name) {
		return invalid("%s.name: String should match pattern '^[a-zA-Z0-9_-]{1,64}$'", at)
	}
	var input map[string]any
	if err := json.Unmarshal(b.Input, &input); err != nil || input == nil {
		return invalid("%s.input: Input should be an object", at)
	}
	c.calls[b.ID] = true
	return nil
}

func (c *conversation) result(at string, b messagesBlock) error {
	if !c.calls[b.ToolUseID] {
		return invalid("%s: unexpected `tool_use_id` found in `tool_result` blocks: %s. "+
			"Each `tool_use` block must have one result, in the next message.", at, b.ToolUseID)
	}
	c.calls[b.ToolUseID] = false
	if len(b.Content) == 0 {
		return nil
	}
	raws, err := blocksOf(b.Content)
	if err != nil {
		return invalid("%s.content: %v", at, err)
	}
	for _, raw := range raws {
		var inner messagesBlock
		if err := strict(raw, &inner); err != nil {
			return invalid("%s.content: %v", at, err)
		}
		if inner.Type == "image" {
			if err := c.image(at, inner); err != nil {
				return err
			}
		}
	}
	return nil
}

// answered checks that the user's message i answered every call.
func (c *conversation) answered(i int) error {
	var open []string
	for id, waits := range c.calls {
		if waits {
			open = append(open, id)
		}
	}
	if len(open) == 0 {
		return nil
	}
	slices.Sort(open)
	return invalid("messages.%d: `tool_use` ids were found without `tool_result` blocks immediately after: %s",
		i-1, strings.Join(open, ", "))
}

// blocksOf gives the blocks of a content, which may be a plain string.
func blocksOf(content json.RawMessage) ([]json.RawMessage, error) {
	var text string
	if json.Unmarshal(content, &text) == nil {
		return []json.RawMessage{mustJSON(object{"type": "text", "text": text})}, nil
	}
	var blocks []json.RawMessage
	err := json.Unmarshal(content, &blocks)
	return blocks, err
}

// strict decodes one JSON value that has no field v doesn't know.
func strict(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("there is something after the JSON value")
	}
	return nil
}
