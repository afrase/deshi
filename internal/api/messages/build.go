// Package messages speaks Anthropic's Messages API.
package messages

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

const (
	// DefaultURL is the vendor's own address.
	DefaultURL = "https://api.anthropic.com"

	version = "2026-10-21"
	// The API needs a limit. This one is for a model nothing is known of.
	defaultOutput = 32_000
)

// Adapter is the api.Adapter for this API.
type Adapter struct{ conn api.Connection }

// New makes an adapter. A connection without an address gets the vendor's.
func New(conn api.Connection) *Adapter {
	conn.URL = cmp.Or(conn.URL, DefaultURL)
	return &Adapter{conn}
}

// Vendors says whether an address is on the vendor's own host.
func Vendors(address string) bool {
	own, _ := url.Parse(DefaultURL)
	u, err := url.Parse(address)
	return err == nil && strings.EqualFold(u.Hostname(), own.Hostname())
}

func (a *Adapter) header() http.Header {
	h := http.Header{}
	h.Set("Anthropic-Version", version)
	if a.conn.Key != "" {
		h.Set("X-Api-Key", a.conn.Key)
	}
	// Gateways that keep records group requests by it. The vendor doesn't.
	if a.conn.Session != "" && !Vendors(a.conn.URL) {
		h.Set("X-Session-Id", a.conn.Session)
	}
	return h
}

// The order of the fields is the order they are sent in.

type body struct {
	Model        string        `json:"model"`
	MaxTokens    int64         `json:"max_tokens"`
	Stream       bool          `json:"stream"`
	CacheControl option        `json:"cache_control"`
	Thinking     *option       `json:"thinking,omitempty"`
	OutputConfig *outputConfig `json:"output_config,omitempty"`
	System       string        `json:"system,omitempty"`
	Tools        []log.Tool    `json:"tools"`
	ToolChoice   *option       `json:"tool_choice,omitempty"`
	Messages     []message     `json:"messages"`
}

type option struct {
	Type    string `json:"type"`
	Display string `json:"display,omitempty"`
}

type outputConfig struct {
	Effort string `json:"effort"`
}

type message struct {
	Role    string `json:"role"`
	Content []any  `json:"content"`
}

type textBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type imageBlock struct {
	Type   string      `json:"type"`
	Source imageSource `json:"source"`
}

type imageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

type callBlock struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	Name  string `json:"name"`
	Input any    `json:"input"`
}

type arguments struct {
	Command string `json:"command"`
	Wait    int    `json:"wait,omitempty"`
}

type resultBlock struct {
	Type    string `json:"type"`
	CallID  string `json:"tool_use_id"`
	Content string `json:"content"`
}

// Build makes the body of a request.
func (a *Adapter) Build(r api.Request) ([]byte, error) {
	b := body{
		Model: r.Model, MaxTokens: cmp.Or(r.Output, defaultOutput), Stream: true,
		CacheControl: option{Type: "ephemeral"}, // marks the last block, whichever that is
		System:       r.Chat.System, Tools: r.Chat.Tools,
	}
	// Not always: some models refuse it, and the newest ones think without
	// being asked.
	if r.Adaptive {
		b.Thinking = &option{Type: "adaptive", Display: "summarized"}
	}
	if r.Effort != "" {
		b.OutputConfig = &outputConfig{r.Effort}
	}
	if r.NoCalls {
		b.ToolChoice = &option{Type: "none"}
	}
	for _, m := range r.Chat.Messages {
		out := message{Role: "user"}
		var err error
		if m.Reply != nil {
			out.Role = "assistant"
			out.Content, err = replyBlocks(*m.Reply)
		} else {
			out.Content, err = userBlocks(m, r.Image)
		}
		if err != nil {
			return nil, err
		}
		b.Messages = append(b.Messages, out)
	}
	data, err := api.Encode(b)
	if extra := string(a.conn.Extra); err != nil || extra == "" || extra == "null" {
		return data, err
	}
	if data, err = api.Merge(data, a.conn.Extra); err != nil {
		return nil, fmt.Errorf("the connection's extra fields: %w", err)
	}
	return data, nil
}

// userBlocks puts the results first, as the API wants it.
func userBlocks(m view.Message, load func(log.Image) ([]byte, error)) ([]any, error) {
	var blocks []any
	for _, r := range m.Results {
		blocks = append(blocks, resultBlock{Type: "tool_result", CallID: r.ID, Content: r.Text})
	}
	for _, p := range m.Parts {
		if p.Image == nil {
			blocks = append(blocks, textBlock{"text", p.Text})
			continue
		}
		data, err := load(*p.Image)
		if err != nil {
			return nil, fmt.Errorf("image %s: %w", p.Image.File, err)
		}
		source := imageSource{Type: "base64", MediaType: p.Image.Type, Data: base64.StdEncoding.EncodeToString(data)}
		blocks = append(blocks, imageBlock{"image", source})
	}
	return blocks, nil
}

func replyBlocks(r view.Reply) ([]any, error) {
	if r.Raw != nil {
		return rawBlocks(r)
	}
	var blocks []any
	if r.Text != "" {
		blocks = append(blocks, textBlock{"text", r.Text})
	}
	for _, c := range r.Calls {
		b := callBlock{Type: "tool_use", ID: c.ID, Name: c.Tool, Input: arguments{c.Command, c.Wait}}
		switch {
		case c.Bad:
			b.Input = struct{}{}
		case c.Input != nil:
			b.Input = c.Input
		}
		blocks = append(blocks, b)
	}
	return blocks, nil
}

// rawBlocks gives the server's own blocks, all of them, in order. The
// signature of a thinking block covers those before it.
func rawBlocks(r view.Reply) ([]any, error) {
	var raws []json.RawMessage
	if err := json.Unmarshal(r.Raw, &raws); err != nil {
		return nil, fmt.Errorf("a reply's own JSON: %w", err)
	}
	var blocks []any
	for _, raw := range raws {
		var b struct{ Type string }
		if err := json.Unmarshal(raw, &b); err != nil {
			return nil, fmt.Errorf("a reply's own JSON: %w", err)
		}
		if r.NoReasoning && (b.Type == "thinking" || b.Type == "redacted_thinking") {
			continue
		}
		blocks = append(blocks, raw)
	}
	if len(blocks) == 0 {
		return nil, errors.New("a reply has nothing to send back")
	}
	return blocks, nil
}
