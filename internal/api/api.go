// Package api is what the adapters for the models' APIs share: the types
// they take and give, the way to a server and back, and what its errors
// mean. Each API's adapter is a package below this one.
package api

import (
	"context"
	"regexp"
	"slices"

	"github.com/afrase/deshi/internal/connect"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// Adapter speaks one API to one connection.
type Adapter interface {
	// Build makes the body of a request. It asks nobody, and the same
	// Request always gives the same bytes.
	Build(r Request) ([]byte, error)
	// Stream sends a body and gives the complete reply. Its pieces go to
	// on as they come. Request and By are left for the caller to fill in. Of
	// each call it gives the server's id, the ToolName and what came as its
	// input, which may be no JSON. What that means the caller knows.
	//
	// With an error it gives what is worth keeping: the text so far, the
	// finished thinking and the usage. No calls are among it, since only a
	// complete reply may run a command. The error is an *Error, or that of
	// ctx if the caller gave up.
	Stream(ctx context.Context, body []byte, on func(Delta)) (log.Reply, error)
}

// Request is a chat with the model that is asked to go on with it.
type Request struct {
	Chat     view.Request
	Model    string
	Effort   string // "" is the server's default, and isn't sent
	Window   int64  // of the model, in tokens; 0: unknown
	Output   int64  // tokens in the longest reply; 0: unknown
	Typed    bool   // the user has set Output, so it is sent where it needn't be
	Adaptive bool   // ask for adaptive thinking
	NoCalls  bool   // the model has to answer in words
	// Without has the Optional fields that the server doesn't take, by name.
	Without []string
	// AutoCache leaves caching to the server without sending CacheMark.
	// It does not say whether the server actually caches the chat.
	AutoCache bool
	Cache     connect.Cache // for how long to cache it; "" is the server's default
	// Image reads an image of the chat.
	Image func(log.Image) ([]byte, error)
}

// CacheMark is the field that asks for a chat to be cached. It is of the Messages
// API, and gateways to it take it over the others too. CacheTTL is the one in it that
// says for how long.
const (
	CacheMark = "cache_control"
	CacheTTL  = "cache_control.ttl"
)

// CacheField reports whether omitting this field rules out an hour of caching.
func CacheField(field string) bool { return field == CacheMark || field == CacheTTL }

// OptionalTTL is CacheTTL for a list of Optional fields. It goes first: without it the
// chat is still cached. The bare word is in others, as "throttled".
var OptionalTTL = Optional{Name: CacheTTL, Words: []string{".ttl", "'ttl'", `"ttl"`, "`ttl`"}, Guess: true}

// CacheControl is the value of CacheMark. It marks the last block of a request, whichever
// that is.
type CacheControl struct {
	Type string        `json:"type"`
	TTL  connect.Cache `json:"ttl,omitempty"`
}

// CacheControl gives what a request says of the cache, nil for nothing.
func (r *Request) CacheControl() *CacheControl {
	if r.AutoCache || slices.Contains(r.Without, CacheMark) {
		return nil
	}
	c := &CacheControl{Type: "ephemeral", TTL: r.Cache}
	if slices.Contains(r.Without, CacheTTL) {
		c.TTL = ""
	}
	return c
}

// Optional is a field that an adapter adds to each request by itself. A server
// that doesn't take it still gives a good reply without.
type Optional struct {
	Name  string
	Words []string // by which a refusal may name it, in lower case
	Guess bool     // to be left out too if a refusal names nothing, those first that come first
	// Valued says that the value is the user's, and only the name is ours. The field
	// is left out if the server doesn't know it, but not if the value is refused.
	Valued bool
}

var notInNames = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

// ToolName gives the name of a tool that a model called in the form that
// servers take. The model may have made it up, and in any other form the reply
// could never go back.
func ToolName(name string) string {
	name = notInNames.ReplaceAllString(name, "_")
	return name[:min(len(name), 64)]
}

// Delta is a piece of a reply, of its text or of its thinking. All pieces
// of one kind make up the Text or the Thinking of the reply.
type Delta struct{ Text, Thinking string }

// Model is what a server says of a model.
type Model struct {
	ID, Name       string
	Window, Output int64    // tokens; 0: not said
	Adaptive       *bool    // it takes adaptive thinking; nil: not said
	Efforts        []string // nil: not said; empty: it takes none
	APIs           []connect.API
	Prices         *connect.Prices // nil: not said
	Other          bool            // the server says that it isn't for a chat
	Gap            connect.Gap
}
