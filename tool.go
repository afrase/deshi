package deshi

import (
	"context"
	"encoding/json"

	"github.com/afrase/deshi/internal/engine"
)

// Tool describes a server's tool by Name, Description and Schema. Schema is
// the JSON Schema of its arguments, an object, or nil for no arguments.
// Set Asks if the tool waits for the user. A new user message cancels the
// question, and later calls in the same reply are skipped.
type Tool = engine.Tool

// ToolResult gives the model Text and, if Failed is set, says it describes
// an error. Images may contain files of any type. The model sees the first
// few pictures that Config.Fit makes fit and the names of the other files.
type ToolResult = engine.ToolResult

// ToolServer has tools for a chat. Its methods may be called by many at a time,
// and a panic in Tools or Call ends no more than the call.
type ToolServer interface {
	// Name is what the model calls it by. It stays the same.
	Name() string
	// Tools gives the server's tools and optional context for this chat.
	// The model sees only Name until it lists the tools. That list includes about.
	// Answer from memory: Tools runs before each message and each call.
	Tools(ctx context.Context) (about string, tools []Tool, err error)
	// Call runs a tool with arguments that are a JSON object. ctx is done when
	// nobody waits for the result any more, as after a Stop. With an error the
	// model reads that the call may or may not have been done, so what the tool
	// itself has to say of a failure belongs in the result.
	Call(ctx context.Context, tool string, arguments json.RawMessage) (ToolResult, error)
}

// Serve gives the chat the host's own tool servers, in place of those before.
// The model is told with the next message what is new and what is gone, and
// calls their tools with the harness's tool mcp. Of two with one name the first
// counts, and it stands before an MCP server of the user with that name.
//
// They hold until the chat is closed, and nothing of them is kept: a fork, or
// the chat when it is opened again, has none until it is given some. A chat that
// began before there was such a tool never has any.
func (s *Session) Serve(servers ...ToolServer) {
	all := make([]engine.ToolServer, len(servers))
	for i, server := range servers {
		all[i] = server
	}
	s.core.Serve(all...)
}

// ShrinkByModel is Shrunk.Why when the model chose the outputs itself.
// Before and After are then zero: no request was refused or retried.
const ShrinkByModel = engine.ShrinkByModel

// PruneContextTool gives a host a tool to offer from ToolServer.Tools when
// the user allows it. Deshi handles the call on the calling session, without
// calling ToolServer.Call. A server that merely uses its name can't prune.
// While the host offers this tool, Deshi tells the model when context use
// reaches 70%, 85% and 95% of the automatic compaction threshold.
func PruneContextTool() Tool { return engine.PruneContextTool() }
