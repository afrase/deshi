package deshi

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync/atomic"
)

// Tool is one tool of a server.
type Tool struct {
	Name        string
	Description string
	Schema      json.RawMessage // of its arguments, a JSON Schema of the type object; nil if it takes none
	// Asks says that the tool waits for the user. A message that they send
	// meanwhile takes the question back at once, and what the model called after
	// it in the same reply doesn't run: it was written before the answer.
	Asks bool
}

// ToolResult is what a tool gave.
type ToolResult struct {
	Text string
	// Images may be of any size and type. The model gets the first few that are
	// one of the types an Image can have, and that Config.Fit makes fit. It gets
	// the names of the others.
	Images []Image
	Failed bool // the tool reported an error, and Text says which
}

// ToolServer has tools for a chat. Its methods may be called by many at a time,
// and a panic in Tools or Call ends no more than the call.
type ToolServer interface {
	// Name is what the model calls it by. It stays the same.
	Name() string
	// Tools gives a few words on the server, and its tools. It is asked before
	// each message and each call, so it answers from memory.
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
// counts.
//
// They hold until the chat is closed, and nothing of them is kept: a fork, or
// the chat when it is opened again, has none until it is given some. A chat that
// began before there was such a tool never has any.
func (s *Session) Serve(servers ...ToolServer) {
	var all []served
	for _, server := range servers {
		name := server.Name()
		if !slices.ContainsFunc(all, func(other served) bool { return other.name == name }) {
			all = append(all, served{name: name, ToolServer: server})
		}
	}
	slices.SortFunc(all, func(a, b served) int { return cmp.Compare(a.name, b.name) })
	s.servers.Store(&all)
}

// served is a server under the name that it had when it was given.
type served struct {
	ToolServer

	name string
}

// serving gives the servers there are now, sorted by name.
func (s *Session) serving() []served {
	if all := s.servers.Load(); all != nil {
		return *all
	}
	return nil
}

// offer is what a server has to offer.
type offer struct {
	name   string
	about  string
	tools  []Tool // sorted by name
	listed bool   // false: it gave no list
}

// offerOf asks a server for its tools.
func (s *Session) offerOf(ctx context.Context, server served) (offer, error) {
	o, err := away(ctx, s, func() (offer, error) {
		about, tools, err := server.Tools(ctx)
		// A host that gives them in another order each time has changed nothing.
		tools = slices.Clone(tools)
		slices.SortStableFunc(tools, func(a, b Tool) int { return cmp.Compare(a.Name, b.Name) })
		return offer{server.name, about, tools, err == nil}, err
	})
	if err != nil {
		return offer{name: server.name}, err
	}
	return o, nil
}

// errNotBegun is what away gives if ctx was done before f began. It never does
// then.
var errNotBegun = errors.New("it was called off before it began")

// away runs f, which calls the host, in a goroutine of its own. It returns when
// f does, or at once when ctx is done, whatever the host does then. After a
// panic the error is errFault.
func away[T any](ctx context.Context, s *Session, f func() (T, error)) (T, error) {
	type answer struct {
		value T
		err   error
	}
	came := make(chan answer, 1)
	var decided atomic.Bool // whether f runs, by who is first
	go func() {
		a := answer{err: errNotBegun}
		defer func() { came <- a }() // also if the host ends the goroutine
		if ctx.Err() != nil || !decided.CompareAndSwap(false, true) {
			return
		}
		a.err = errFault
		s.protect(func() { a.value, a.err = f() })
	}()
	select {
	case a := <-came:
		return a.value, a.err
	case <-ctx.Done():
	}
	if decided.CompareAndSwap(false, true) {
		return answer{}.value, errNotBegun
	}
	select { // both may have come at once
	case a := <-came:
		return a.value, a.err
	default:
		return answer{}.value, context.Cause(ctx)
	}
}
