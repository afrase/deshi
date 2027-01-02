// Package deshi is a small coding agent to embed: it sends a chat to a
// model, runs the shell commands the model asks for, calls the tools that the
// program around it gives, and sends the results back.
package deshi

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/afrase/deshi/internal/engine"
	"github.com/afrase/deshi/prompt"
)

// Config is what a Harness needs of the program around it.
type Config struct {
	// Home is the folder of the chats and connections, an absolute path. It
	// is made when it is needed.
	Home string
	// Env gives the environment as "NAME=value" for each command and each MCP
	// server of a chat, and for each key or header that names a variable.
	// session is "" where no chat is involved. nil is the program's own
	// environment. Of a connection's header, ${DESHI_SESSION} is always the
	// chat's id and never asked for here.
	Env func(session string) []string
	// Log gets what only a developer needs, never prompts, output or keys.
	// nil drops it.
	Log *slog.Logger
	// HTTP makes the requests; nil is a client of the harness's own.
	HTTP *http.Client
	// Program is the program's name, as others that use the same chats see it.
	Program string
	// Prompt gives a trusted Go text template for a new chat. nil uses
	// DefaultPrompt and "" gives no text. The chat and its forks keep
	// the result for good.
	Prompt func() string
	// System gives what a new chat tells the model of the program around it,
	// after the prompt. It is kept in the same way. nil or "" adds nothing.
	System func() string
	// Instructions appends text after System, with the same facts that Prompt
	// gets. A host can use prompt.Render for a user's own template. An error
	// stops Create before the chat is written.
	Instructions func(prompt.Data) (string, error)
	// PruneContext reports the host's setting for new chat templates. nil
	// means false. Only ToolServer.Tools controls availability of the tool.
	PruneContext func() bool
	// ProjectInstructions decides whether to read AGENTS.md or CLAUDE.md
	// for the first message, a change of folder or a compaction. nil: always.
	// It runs on the session goroutine and must not call back into the session.
	// It does not control skills or prevent the model from reading files.
	ProjectInstructions func(folder string) bool
	// Fit makes a picture that a tool gave small enough for a server, or fails if
	// it can't be read. The model gets the name of the file then. nil sends every
	// picture as it is.
	Fit func(Image) (Image, error)
	// ServerNames are those of the program's own tool servers. No MCP server in a
	// file can have one of them, or one that only looks different.
	ServerNames []string
	// ProjectServers says whether the servers in the .mcp.json of the project that
	// folder is in may be used. Those are programs that somebody else chose, so a
	// program may want to ask its user first: ProjectMCPServers gives them. It is
	// asked each time, also for each message of a chat, so an answer can be taken
	// back. It must not call MCPServers, which asks it. nil: always.
	ProjectServers func(folder string) bool
	// Catalog is the address of a public list of models, as ModelsDev. It says what
	// servers leave out of theirs. Refresh fetches it if the copy is over a day old. The
	// request says nothing of the user or the models, and it is never part of a turn. ""
	// is for no list: nothing is fetched, and a copy that is there isn't used.
	Catalog string
	// UseCatalog says whether the list may be used now. It is asked each time the
	// harness reads the list, not by a snapshot from CatalogEstimator. nil: always.
	UseCatalog func() bool
	// Cache sets the default duration on Messages where cache writes have a price.
	// "" means CacheHour. CacheMinutes is cheaper for a one-shot program. On other
	// APIs, only Connection.Cache can request the Messages cache_control field.
	Cache Cache
}

// ModelsDev is the address of the list of https://models.dev, for Config.Catalog.
const ModelsDev = "https://models.dev/api.json"

// Harness has the chats and connections of one folder. It may be used by
// many at a time.
type Harness struct {
	core *engine.Harness
}

// New makes a harness. Of the home folder it touches only what a crash left
// there long ago.
func New(c Config) (*Harness, error) {
	h, err := engine.New(engine.Config(c))
	if err != nil {
		return nil, err
	}
	return &Harness{core: h}, nil
}

// DefaultPrompt is what a new chat tells the model first, if Config.Prompt is
// nil. A program can show it to the user and let them change it.
//
// It is a Go text template over prompt.Data. See prompt.System for the
// placeholders that older prompts used.
//
// The working directory, system and start date are separate from the
// prompt. They accompany the first message, including after compaction.
func DefaultPrompt() string { return engine.DefaultPrompt() }

// Info is what a list shows of a chat.
type Info = engine.Info

// Create makes a new chat whose commands run in folder, an absolute path. It
// takes no message before a model is picked, here or with SetOptions.
func (h *Harness) Create(ctx context.Context, folder string, o Options) (*Session, error) {
	return session(h.core.Create(ctx, folder, engine.Options(o)))
}

// Open opens a chat again. A chat can be open only once at a time in one
// Harness. Other programs may have it open too, but only one works in it.
//
// If the program that worked in it last has crashed, Open ends what that one
// left running and writes the end of its turn. It starts nothing.
func (h *Harness) Open(ctx context.Context, id string) (*Session, error) {
	return session(h.core.Open(ctx, id))
}

// List gives the chats that work in folder, or all for "", the newest first.
func (h *Harness) List(ctx context.Context, folder string) ([]Info, error) {
	return h.core.List(ctx, folder)
}

// Delete removes a chat with all its files. It closes it first if it is open
// here. While another program works in it, the error is a *BusyError.
func (h *Harness) Delete(ctx context.Context, id string) error {
	return h.core.Delete(ctx, id)
}

// Complete asks a model for one text without a chat, as for the title of something.
// The model gets the instructions, the text and nothing else: no prompt of
// Config, no tools, skills or notes, and nothing of any chat or folder. Neither may
// be blank. The answer comes whole and trimmed.
//
// Only that model of that connection is asked, with its key or sign-in, and never
// another one. It gets the lowest effort that it is known to take, else the server's
// default. The reply has at most 1,024 tokens with what the model thinks, or fewer
// if the limit of the model is lower. A ChatGPT plan takes no such limit, and where
// another server refuses it the request goes out without.
//
// Nothing of the texts is written to the disk or to Config.Log. What a server
// refuses of the model's settings is remembered for later requests, as in a chat.
//
// A busy server is asked again as in a turn, which can take minutes: give ctx a
// deadline. Close ends it with ErrClosed. An error of the server is an *Error, which
// may repeat words of the request. It is one of KindNoAnswer if the model refused,
// was cut off, wanted a tool or wrote nothing. Beside an error the Answer has no text
// but the usage so far.
func (h *Harness) Complete(ctx context.Context, connection, model, instructions, text string) (Answer, error) {
	return h.core.Complete(ctx, connection, model, instructions, text)
}

// CompleteWithTitle is Complete for an app that goes by a name of its own. Each
// request of this call, also when it is sent again, has title in its X-Title header
// instead of Deshi. A blank title stands for Deshi, and one with a line break or
// another control character is an error.
//
// An X-Title in the connection's Headers still wins, however it is written, and an
// empty one there removes the header. Nothing of the title is kept: chats, model
// lists and other completions, also those that run at the same time, don't get it.
// The server and any gateway before it can read it, so it should be the name of the
// app and nothing private.
func (h *Harness) CompleteWithTitle(ctx context.Context, connection, model, instructions, text, title string) (Answer, error) {
	return h.core.CompleteWithTitle(ctx, connection, model, instructions, text, title)
}

// Close closes every open chat, as Session.Close does, all at once, and ends the
// checks of MCP servers, the sign-ins and the completions that go on.
func (h *Harness) Close(ctx context.Context) error {
	return h.core.Close(ctx)
}
