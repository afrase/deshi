// Package completions speaks OpenAI's Chat Completions API, and what other servers have
// made of it.
package completions

import (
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
	usageAsked = "stream_options"
	store      = "store"
	cacheKey   = "prompt_cache_key"
	cacheMark  = "cache_control" // of gateways that hand the request on to another API
	thought    = "messages.reasoning"
	maxOutput  = "max_completion_tokens"
)

// Optional has them. The longest reply goes out by its older name where the newer
// one is not known. The last one is what the server itself sent with a reply: a few
// servers don't take it back.
var Optional = []api.Optional{
	{Name: usageAsked, Words: []string{usageAsked, "include_usage"}, Guess: true},
	{Name: store, Words: []string{"'store'", `"store"`, "`store`"}, Guess: true},
	{Name: cacheKey, Words: []string{cacheKey}, Guess: true},
	{Name: cacheMark, Words: []string{cacheMark}, Guess: true},
	{Name: maxOutput, Words: []string{maxOutput}, Valued: true},
	{Name: thought, Words: []string{
		"property 'reasoning'", "property 'reasoning_content'", "property 'reasoning_details'", "property 'thinking_blocks'",
		"].reasoning", "].thinking_blocks",
	}},
}

// Adapter is the api.Adapter for this API.
type Adapter struct{ conn api.Connection }

// New makes an adapter.
func New(conn api.Connection) *Adapter { return &Adapter{conn} }

// The order of the fields is the order they are sent in.

type body struct {
	Model         string         `json:"model"`
	Stream        bool           `json:"stream"`
	StreamOptions *streamOptions `json:"stream_options,omitempty"`
	Store         *bool          `json:"store,omitempty"` // the chat is ours to keep
	MaxOutput     int64          `json:"max_completion_tokens,omitempty"`
	MaxTokens     int64          `json:"max_tokens,omitempty"` // its older name
	Effort        string         `json:"reasoning_effort,omitempty"`
	CacheKey      string         `json:"prompt_cache_key,omitempty"`
	CacheControl  *kind          `json:"cache_control,omitempty"`
	Tools         []tool         `json:"tools,omitempty"`
	ToolChoice    string         `json:"tool_choice,omitempty"`
	Messages      []any          `json:"messages"`
}

type kind struct {
	Type string `json:"type"`
}

type streamOptions struct {
	Usage bool `json:"include_usage"`
}

type tool struct {
	Type     string   `json:"type"`
	Function function `json:"function"`
}

type function struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters"`
}

// message is one of the prompt, the user or the model. Content is text, parts, or
// nil beside calls.
type message struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
	Calls   []call `json:"tool_calls,omitempty"`
}

type resultMessage struct {
	Role    string `json:"role"`
	CallID  string `json:"tool_call_id"`
	Content string `json:"content"` // this API takes nothing but text here
}

type textPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type imagePart struct {
	Type  string   `json:"type"`
	Image imageURL `json:"image_url"`
}

type imageURL struct {
	URL string `json:"url"`
}

type call struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function called `json:"function"`
}

type called struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type arguments struct {
	Command string `json:"command"`
	Wait    int    `json:"wait,omitempty"`
}

// Build makes the body of a request.
func (a *Adapter) Build(r api.Request) ([]byte, error) {
	takes := func(field string) bool { return !slices.Contains(r.Without, field) }
	b := body{Model: r.Model, Stream: true, Effort: r.Effort}
	if takes(usageAsked) {
		b.StreamOptions = &streamOptions{true}
	}
	if takes(store) {
		b.Store = new(bool)
	}
	if r.Typed { // else the server knows best, and what the model thinks would count too
		if b.MaxOutput = r.Output; !takes(maxOutput) {
			b.MaxOutput, b.MaxTokens = 0, r.Output
		}
	}
	if takes(cacheKey) {
		b.CacheKey = r.Chat.CacheKey
	}
	if takes(cacheMark) {
		b.CacheControl = &kind{"ephemeral"}
	}
	for _, t := range r.Chat.Tools {
		b.Tools = append(b.Tools, tool{"function", function{t.Name, t.Description, t.Schema}})
	}
	if r.NoCalls && b.Tools != nil {
		b.ToolChoice = "none"
	}
	b.Messages = []any{message{Role: "system", Content: r.Chat.System}}
	ours := false // whether the last calls went out with our own ids
	for _, m := range r.Chat.Messages {
		if m.Reply != nil {
			reply, err := a.reply(*m.Reply, takes(thought))
			if err != nil {
				return nil, err
			}
			b.Messages, ours = append(b.Messages, reply), m.Reply.Raw == nil
			continue
		}
		more, err := user(m, ours, r.Image)
		if err != nil {
			return nil, err
		}
		b.Messages = append(b.Messages, more...)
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

// plainID gives one of our ids, as c7, in nine letters and digits: some models
// take no other form.
func plainID(id string) string {
	if number, ok := strings.CutPrefix(id, "c"); ok && len(number) < 8 {
		return "c" + strings.Repeat("0", 8-len(number)) + number
	}
	return id
}

// user gives a message for each result, and then one with all the rest. Images
// stand there too, and a line before each says which call it is from.
//
// Without an image the content is one text, since not every server takes parts.
func user(m view.Message, ours bool, load func(log.Image) ([]byte, error)) ([]any, error) {
	id := func(id string) string {
		if ours {
			return plainID(id)
		}
		return id
	}
	var messages []any
	for _, r := range m.Results {
		messages = append(messages, resultMessage{"tool", id(r.ID), r.Text})
	}
	var texts []string
	var parts []any
	add := func(text string) {
		texts = append(texts, text)
		parts = append(parts, textPart{"text", text})
	}
	images := false
	for _, p := range m.Parts {
		if p.Result != "" {
			add("Picture from call " + id(p.Result) + ":")
		}
		if p.Image == nil {
			add(p.Text)
			continue
		}
		data, err := load(*p.Image)
		if err != nil {
			return nil, fmt.Errorf("image %s: %w", p.Image.File, err)
		}
		images = true
		parts = append(parts, imagePart{"image_url", imageURL{"data:" + p.Image.Type + ";base64," + base64.StdEncoding.EncodeToString(data)}})
	}
	switch {
	case images:
		messages = append(messages, message{Role: "user", Content: parts})
	case texts != nil:
		messages = append(messages, message{Role: "user", Content: strings.Join(texts, "\n\n")})
	}
	return messages, nil
}

// reply gives an earlier reply. thoughts says whether the server takes back what
// the model thought.
func (a *Adapter) reply(r view.Reply, thoughts bool) (any, error) {
	if r.Raw != nil {
		return a.raw(r, thoughts)
	}
	m := message{Role: "assistant"}
	if r.Text != "" {
		m.Content = r.Text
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
		m.Calls = append(m.Calls, call{plainID(c.ID), "function", called{c.Tool, string(input)}})
	}
	if name := a.conn.Reasoning; name != "" && name != noReasoning {
		return withThought(m, name, "")
	}
	return m, nil
}

// noReasoning is the user's word for a server that is to get none back.
const noReasoning = "none"

// raw gives the server's own message. What the model thought has no field in this
// API, and each server has made up its own. So it goes back under the name that it
// came with, unless the user has said which it is.
func (a *Adapter) raw(r view.Reply, thoughts bool) (any, error) {
	m, err := orderedjson.ParseObject(r.Raw)
	if err != nil {
		return nil, fmt.Errorf("a reply's own JSON: %w", err)
	}
	name := a.conn.Reasoning
	text := ""
	if name != "" && !r.Forget {
		var fields map[string]any
		if err := json.Unmarshal(r.Raw, &fields); err != nil {
			return nil, fmt.Errorf("a reply's own JSON: %w", err)
		}
		_, text = thinkingIn(fields, "")
	}
	m = slices.DeleteFunc(m, func(f orderedjson.Field) bool {
		return view.IsThought(f.Name) && (name != "" || !thoughts || r.Forget || r.NoReasoning && view.IsBound(f.Name))
	})
	if string(m.Get("content")) == "null" && m.Get("tool_calls") == nil {
		return nil, errors.New("a reply has nothing to send back")
	}
	if name == "" || name == noReasoning {
		return m, nil
	}
	return withThought(m, name, text)
}

// withThought adds the reasoning of a reply in the field that the user has named.
// It is there also if it is empty: a server that wants it misses it in any reply.
func withThought(m any, name, text string) (any, error) {
	raw, err := orderedjson.Encode(m)
	if err != nil {
		return nil, err
	}
	o, err := orderedjson.ParseObject(raw)
	if err != nil {
		return nil, err
	}
	value, err := orderedjson.Encode(text)
	if err != nil {
		return nil, err
	}
	return o.With(name, value), nil
}
