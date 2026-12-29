package deshi

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync/atomic"

	"github.com/afrase/deshi/internal/servers"
)

// Tool is one tool of a server.
type Tool struct {
	Name        string
	Description string
	Schema      json.RawMessage // of its arguments, a JSON Schema of the type object; nil if it takes none
	// Asks says that the tool waits for the user. A message that they send
	// meanwhile takes the question back at once, and what the model called after
	// it in the same reply doesn't run: it was written before the answer.
	Asks  bool
	prune bool // only PruneContextTool; never from a server on the wire
}

// ToolResult is what a tool gave.
type ToolResult struct {
	Text string
	// Images may be of any size and type. The model gets the first few that are
	// one of the types an Image can have, and that Config.Fit makes fit. It gets
	// the names of the others, which may be files of any other type too.
	Images []Image
	Failed bool // the tool reported an error, and Text says which

	uris []string // of Images, "" for one that has none; nil if none has one
	lost string   // what the model has to hear of the server beside it; "" for nothing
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
// counts, and it stands before an MCP server of the user with that name.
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

// serving gives the servers there are now, sorted by name: the host's and the
// user's.
func (s *Session) serving() []served {
	var all []served
	if given := s.servers.Load(); given != nil {
		all = slices.Clone(*given)
	}
	if shown := s.user.shown.Load(); shown != nil {
		for _, server := range *shown {
			if !s.hosts(server.name) {
				all = append(all, server)
			}
		}
	}
	slices.SortStableFunc(all, func(a, b served) int { return cmp.Compare(a.name, b.name) })
	return all
}

// offer is what a server has to offer.
type offer struct {
	name   string
	about  string
	tools  []Tool // sorted by name
	listed bool   // false: it gave no list
	entry  string // the mark of its entry in a file; "" for one of the host's own
	kept   bool   // the list is an old one, that another chat may have got
}

// know takes in a list of an MCP server.
func (o *offer) know(list servers.Tools) {
	o.about, o.tools, o.listed = list.About, make([]Tool, len(list.Tools)), true
	for i, t := range list.Tools {
		o.tools[i] = Tool{Name: t.Name, Description: t.Description, Schema: t.Schema}
	}
	o.sort()
}

// sort puts the tools in the order of their names. A server that gives them in
// another order each time has changed nothing.
func (o *offer) sort() {
	slices.SortStableFunc(o.tools, func(a, b Tool) int { return cmp.Compare(a.Name, b.Name) })
}

// find gives the place of a tool, -1 if there is none of that name.
func (o *offer) find(tool string) int {
	return slices.IndexFunc(o.tools, func(t Tool) bool { return t.Name == tool })
}

// offerOf asks a server for its tools. One of the user's is not reached for that.
func (s *Session) offerOf(ctx context.Context, server served) (offer, error) {
	if u, ok := server.ToolServer.(*userServer); ok {
		return u.offers(), nil
	}
	o, err := away(ctx, s, func() (offer, error) {
		about, tools, err := server.Tools(ctx)
		o := offer{name: server.name, about: about, tools: slices.Clone(tools), listed: err == nil}
		o.sort()
		return o, err
	})
	if err != nil {
		return offer{name: server.name}, err
	}
	return o, nil
}

// errNotBegun is what away gives if ctx was done before f began. It never does
// then. The same holds for a command that was called off.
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
