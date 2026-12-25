// Package api is what the adapters for the models' APIs share: the types
// they take and give, the way to a server and back, and what its errors
// mean. Each API's adapter is a package below this one.
package api

import (
	"context"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// Adapter speaks one API to one connection.
type Adapter interface {
	// Build makes the body of a request. It asks nobody, and the same
	// Request always gives the same bytes.
	Build(r Request) ([]byte, error)
	// Stream sends a body and gives the complete reply. Its pieces go to
	// on as they come. Request, By and each call's own id are left for the
	// caller to fill in.
	//
	// With an error it gives what is worth keeping: the text so far, the
	// finished thinking and the usage. No calls are among it, since only a
	// complete reply may run a command. The error is an *Error, or that of
	// ctx if the caller gave up.
	Stream(ctx context.Context, body []byte, on func(Delta)) (log.Reply, error)
	// Models asks for the server's whole list. What a gateway leaves out of it
	// is asked for apart, for a few seconds, and is no error if it isn't there.
	Models(ctx context.Context) ([]Model, error)
}

// Request is a chat with the model that is asked to go on with it.
type Request struct {
	Chat     view.Request
	Model    string
	Effort   string // "" is the server's default, and isn't sent
	Output   int64  // tokens in the longest reply; 0: unknown
	Adaptive bool   // ask for adaptive thinking
	NoCalls  bool   // the model has to answer in words
	// Image reads an image of the chat.
	Image func(log.Image) ([]byte, error)
}

// Delta is a piece of a reply, of its text or of its thinking. All pieces
// of one kind make up the Text or the Thinking of the reply.
type Delta struct{ Text, Thinking string }

// Model is what a server says of a model.
type Model struct {
	ID, Name       string
	Window, Output int64    // tokens; 0: not said
	Adaptive       *bool    // it takes adaptive thinking; nil: not said
	Efforts        []string // weakest first; nil: not said
}
