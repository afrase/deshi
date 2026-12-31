// Package responses speaks OpenAI's Responses API.
package responses

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/orderedjson"
	"github.com/afrase/deshi/internal/view"
)

// The fields that Build adds by itself, beside the effort. Not every server that
// speaks this API knows them all.
const (
	summary  = "reasoning.summary"
	include  = "include"
	cacheKey = "prompt_cache_key"

	encrypted = "reasoning.encrypted_content"
)

// Optional has them, those first that the fewest servers know.
var Optional = []api.Optional{
	api.OptionalTTL,
	{Name: api.CacheMark, Words: []string{api.CacheMark}, Guess: true},
	{Name: cacheKey, Words: []string{cacheKey}, Guess: true},
	{Name: summary, Words: []string{summary, "reasoning summar", "'summary'", "'reasoning'"}, Guess: true},
	{Name: include, Words: []string{"'include", encrypted, "encrypted content is not supported"}, Guess: true},
}

// Adapter is the api.Adapter for this API.
type Adapter struct{ conn api.Connection }

// New makes an adapter.
func New(conn api.Connection) *Adapter { return &Adapter{conn} }

// The order of the fields is the order they are sent in.

type body struct {
	Model        string            `json:"model"`
	Stream       bool              `json:"stream"`
	Store        bool              `json:"store"` // the chat is ours to keep
	MaxOutput    int64             `json:"max_output_tokens,omitempty"`
	Reasoning    *reasoning        `json:"reasoning,omitempty"`
	Include      []string          `json:"include,omitempty"`
	CacheKey     string            `json:"prompt_cache_key,omitempty"`
	CacheControl *api.CacheControl `json:"cache_control,omitempty"`
	Tools        []tool            `json:"tools,omitempty"` // not every server takes an empty list
	ToolChoice   string            `json:"tool_choice,omitempty"`
	Input        []any             `json:"input"`
}

type reasoning struct {
	Effort  string `json:"effort,omitempty"`
	Summary string `json:"summary,omitempty"`
}

type tool struct {
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters"`
	Strict      bool            `json:"strict"` // else the server would want every argument to be required
}

type message struct {
	Type    string `json:"type"`
	Role    string `json:"role"`
	Content []any  `json:"content"`
}

type textPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type imagePart struct {
	Type string `json:"type"`
	URL  string `json:"image_url"`
}

type callItem struct {
	Type      string `json:"type"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type arguments struct {
	Command string `json:"command"`
	Wait    int    `json:"wait,omitempty"`
}

type resultItem struct {
	Type   string `json:"type"`
	CallID string `json:"call_id"`
	Output any    `json:"output"` // text, or parts if there are images
}

// Build makes the body of a request.
func (a *Adapter) Build(r api.Request) ([]byte, error) {
	takes := func(field string) bool { return !slices.Contains(r.Without, field) }
	b := body{Model: r.Model, Stream: true, CacheControl: r.CacheControl()}
	if r.Typed { // else the server knows best, and what the model thinks would count too
		b.MaxOutput = r.Output
	}
	how := reasoning{Effort: r.Effort}
	if takes(summary) {
		how.Summary = "auto"
	}
	if how != (reasoning{}) {
		b.Reasoning = &how
	}
	if takes(include) {
		b.Include = []string{encrypted}
	}
	if takes(cacheKey) {
		b.CacheKey = r.Chat.CacheKey
	}
	for _, t := range r.Chat.Tools {
		b.Tools = append(b.Tools, tool{"function", t.Name, t.Description, t.Schema, false})
	}
	if r.NoCalls { // the tools stay: without them the reasoning so far would be of no use
		b.ToolChoice = "none"
	}
	// As a message of its own the prompt is a part of the chat, which the field
	// for instructions isn't.
	b.Input = append(b.Input, message{"message", "developer", []any{textPart{"input_text", r.Chat.System}}})
	for _, m := range r.Chat.Messages {
		var items []any
		var err error
		if m.Reply != nil {
			items, err = replyItems(*m.Reply)
		} else {
			items, err = userItems(m, r.Image)
		}
		if err != nil {
			return nil, err
		}
		b.Input = append(b.Input, items...)
	}
	data, err := orderedjson.Encode(b)
	if extra := string(a.conn.Extra); err != nil || extra == "" || extra == "null" {
		return data, err
	}
	if data, err = api.Merge(data, a.conn.Extra); err != nil {
		return nil, fmt.Errorf("the connection's extra fields: %w", err)
	}
	return data, nil
}

// userItems gives the results, each with its own images, and then one message.
func userItems(m view.Message, load func(log.Image) ([]byte, error)) ([]any, error) {
	of := map[string][]any{} // the parts of each result, "" for the message
	for _, p := range m.Parts {
		var part any = textPart{"input_text", p.Text}
		if p.Image != nil {
			data, err := load(*p.Image)
			if err != nil {
				return nil, fmt.Errorf("image %s: %w", p.Image.File, err)
			}
			part = imagePart{"input_image", "data:" + p.Image.Type + ";base64," + base64.StdEncoding.EncodeToString(data)}
		}
		of[p.Result] = append(of[p.Result], part)
	}
	var items []any
	for _, r := range m.Results {
		item := resultItem{"function_call_output", r.ID, r.Text}
		if parts := of[r.ID]; parts != nil {
			item.Output = append([]any{textPart{"input_text", r.Text}}, parts...)
		}
		items = append(items, item)
	}
	if parts := of[""]; parts != nil {
		items = append(items, message{"message", "user", parts})
	}
	return items, nil
}

func replyItems(r view.Reply) ([]any, error) {
	if r.Raw != nil {
		return rawItems(r)
	}
	var items []any
	if r.Text != "" {
		items = append(items, message{"message", "assistant", []any{textPart{"output_text", r.Text}}})
	}
	for _, c := range r.Calls {
		input := json.RawMessage("{}")
		switch {
		case c.Bad:
		case c.Input != nil:
			input = c.Input
		default:
			var err error
			if input, err = orderedjson.Encode(arguments{c.Command, c.Wait}); err != nil {
				return nil, err
			}
		}
		items = append(items, callItem{"function_call", c.ID, c.Tool, string(input)})
	}
	return items, nil
}

// rawItems gives the server's own items in their order. If the reasoning is left
// out, or a part of it can't go back, all of it goes, and the ids of the rest
// too: by them the server would look for the reasoning that they came with.
func rawItems(r view.Reply) ([]any, error) {
	var raws []json.RawMessage
	if err := json.Unmarshal(r.Raw, &raws); err != nil {
		return nil, fmt.Errorf("a reply's own JSON: %w", err)
	}
	items := make([]item, len(raws))
	without := r.NoReasoning
	for i, raw := range raws {
		if err := json.Unmarshal(raw, &items[i]); err != nil {
			return nil, fmt.Errorf("a reply's own JSON: %w", err)
		}
		without = without || items[i].Type == "reasoning" && !items[i].carries()
	}
	var out []any
	for i, raw := range raws {
		if !without {
			out = append(out, raw)
			continue
		}
		if items[i].Type == "reasoning" {
			continue
		}
		o, err := orderedjson.ParseObject(raw)
		if err != nil {
			return nil, fmt.Errorf("a reply's own JSON: %w", err)
		}
		out = append(out, slices.DeleteFunc(o, func(f orderedjson.Field) bool { return f.Name == "id" }))
	}
	if len(out) == 0 {
		return nil, errors.New("a reply has nothing to send back")
	}
	return out, nil
}

// item has the fields of all items of a reply that matter here.
type item struct {
	Type, ID, Status, Name string

	CallID    string  `json:"call_id"`
	Arguments *string // nil: none came
	Content   []part
	Summary   []part
	Encrypted string `json:"encrypted_content"`
}

type part struct{ Type, Text, Refusal string }

// carries says whether an item of reasoning has the reasoning in it. With its id
// alone it would have to be in the server's own store, and we ask for that not to
// be done.
func (i *item) carries() bool { return i.Encrypted != "" || len(i.Content) > 0 }

// arguments gives those of a call; "" if none came.
func (i *item) arguments() string {
	if i.Arguments == nil {
		return ""
	}
	return *i.Arguments
}

// texts gives what an item says to people.
func (i *item) texts() (said, thought []string) {
	all := i.Content
	if i.Type == "reasoning" {
		if len(i.Summary) > 0 {
			all = i.Summary
		}
	} else if i.Type != "message" {
		return nil, nil
	}
	for _, p := range all {
		if text := cmp.Or(p.Text, p.Refusal); strings.TrimSpace(text) == "" {
			continue
		} else if i.Type == "reasoning" {
			thought = append(thought, text)
		} else {
			said = append(said, text)
		}
	}
	return said, thought
}
