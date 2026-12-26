package deshi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"

	"github.com/afrase/deshi/internal/servers"
)

type (
	// MCPServer is a tool server of the Model Context Protocol as it is written
	// down: in the user's own file, mcp.json in Config.Home, or in the .mcp.json of
	// a project. ${NAME} in it stands for a variable of the environment.
	//
	// Entry gives the original JSON, including unknown fields. Variables lists
	// the environment names it uses. Fill expands them, FillURL expands the
	// address alone, and SignsIn says whether browser sign-in is available.
	// Runs compares the settings that determine if a connection can be reused.
	//
	// Entry, Env, Headers, Args and URL may contain keys. Secrets lists values
	// to hide after expansion. It does not identify every possible key.
	MCPServer = servers.Server
	// MCPKind is how a server is reached.
	MCPKind = servers.Kind
	// MCPOAuth is what the user says of the sign-in to a server, which most need
	// nothing of. ClientSecret is a key like those in Headers.
	MCPOAuth = servers.OAuth
)

// The kinds.
const (
	MCPLocal  = servers.Local  // a program that is started here
	MCPRemote = servers.Remote // an address
)

// MCPHow is how it stands with a server, in words a program can act on.
type MCPHow string

// The states of a server.
const (
	MCPOff         MCPHow = "off"             // the user has turned it off
	MCPNotAllowed  MCPHow = "not allowed"     // it is a project's, and Config.ProjectServers says no; Server.Off says if it is off too
	MCPNotChecked  MCPHow = "not checked"     // nothing is known to be wrong with it, but nobody has asked it now
	MCPOK          MCPHow = "ok"              // it was reached
	MCPFailed      MCPHow = "failed"          // it can't be used, and Err says why
	MCPNeedsSignIn MCPHow = "needs a sign-in" // Err is a *SignInError
)

// MCPState is a server and how it stands with it.
type MCPState struct {
	Server MCPServer
	// Project says that it is from the .mcp.json of the project and not from the
	// user's own file. Those are two ways to change it: the functions with Project
	// in their names are for these.
	Project bool
	How     MCPHow
	// Tools are those that it had when it was last reached, by a check or by a
	// chat. nil means that it never was, as it is written down now.
	Tools []Tool
	// SignedIn says that the user has signed in, so that SignOut makes sense. If
	// that still holds only a check can say.
	SignedIn bool
	Err      error // in words for the user, without a key
}

// MCPServers gives the servers that a chat in folder can use, and those that it
// can't with the reason. "" is for the user's own servers alone. No server is
// started or asked for this, so a host can call it whenever it shows them.
//
// Of two with one name only the project's is there, also if it is off, but not if
// its entry can't be used: ProjectMCPServers has all of the project's, and "" all
// of the user's. While Config.ProjectServers says no, both are there.
//
// If a file can't be read the error says why, and the servers of the other one
// are there beside it.
func (h *Harness) MCPServers(folder string) ([]MCPState, error) {
	var bad []error
	all, err := h.servers.List()
	if err != nil {
		bad = append(bad, err)
	}
	allowed := true
	var project []servers.Server
	if folder != "" {
		project, err = h.servers.Project(folder, h.user)
		// If there are some beside the error, it is the user's file that is broken.
		if err != nil && (project == nil || len(bad) == 0) {
			bad = append(bad, err)
		}
		if allowed = h.projectCounts(folder); allowed {
			all = servers.Together(all, project)
		} else {
			all = append(all, project...)
		}
	}
	lists, err := h.servers.Tools(all)
	if err != nil {
		bad = append(bad, err)
	}
	env := h.config.Env("")
	states := make([]MCPState, len(all))
	for i, server := range all {
		states[i] = MCPState{Server: server, Project: server.Source != h.servers.Path(), How: MCPNotChecked}
		if lists[i] != nil {
			var o offer
			o.know(*lists[i])
			states[i].Tools = o.tools
		}
		states[i].SignedIn = h.signedIn(server)
		_, unfilled := server.Fill(h.projectEnv(server, env))
		switch {
		case !allowed && states[i].Project:
			states[i].How = MCPNotAllowed
		case server.Off:
			states[i].How = MCPOff
		case unfilled != nil:
			states[i].How, states[i].Err = MCPFailed, &serverError{server.Name, " can't be used: " + unfilled.Error(), unfilled}
		}
	}
	return states, errors.Join(bad...)
}

// SaveMCPServer adds a server to the user's own file, or changes the one of its
// name. What else is in the file stays, also in the server's entry what this
// version doesn't know. Its Source and its Err don't count. Every open chat has
// it from its next message on. With another address the user has to sign in again.
//
// One with an Err can be mended that way: give the server back with what is wrong
// put right. If the entry has something that MCPServer can't show, and nothing is
// given in its place, nothing is saved and the error says what it is.
func (h *Harness) SaveMCPServer(server MCPServer) error {
	defer h.serversChanged()
	server.Err = nil
	return h.changeServer(server.Name, h.ownAccount, func() error { return h.servers.Save(server) })
}

// SaveMCPEntry is SaveMCPServer for an entry as JSON, as it stands beside a name
// in the file: {"command": "...", "args": [...]}. It takes the place of the whole
// entry of that name, so what isn't in it any more is gone. MCPServer.Entry gives
// the one that there is. One that could not be used isn't saved.
func (h *Harness) SaveMCPEntry(name string, entry json.RawMessage) error {
	defer h.serversChanged()
	return h.changeServer(name, h.ownAccount, func() error { return h.servers.SaveEntry(name, entry) })
}

// changeServer forgets the sign-in to a server that has another address after the
// change.
func (h *Harness) changeServer(name string, account findAccount, change func() error) error {
	before, _ := account(name)
	if err := change(); err != nil {
		return err
	}
	// If a variable of the address isn't set now, that says nothing of the sign-in.
	if after, err := account(name); err == nil && before != nil && before != after {
		h.forgetSignIn(before, name)
	}
	return nil
}

// DeleteMCPServer takes a server out of the user's own file. Chats that use it
// lose it at once. A sign-in is forgotten, but the server isn't told: SignOut
// does that, if it is called before.
//
// A sign-in is for a name and an address, whichever file has them. So it stays if
// the project of one of these folders has the server too and may be used.
// Nobody looks at other projects: there the user has to sign in again.
func (h *Harness) DeleteMCPServer(name string, folders ...string) error {
	defer h.serversChanged()
	return h.deleteServer(name, h.accountBut(folders), func() error { return h.servers.Remove(name) })
}

func (h *Harness) deleteServer(name string, account findAccount, remove func() error) error {
	before, unknown := account(name)
	if err := remove(); err != nil {
		return err
	}
	if unknown != nil {
		h.config.Log.Warn("if there was a sign-in to a server that is gone, the key store still has it", "server", name, "error", unknown)
	}
	if before != nil {
		h.forgetSignIn(before, name)
	}
	return nil
}

// TurnMCPServer turns one of the user's own servers on or off, and changes
// nothing else of it. Chats that use it lose it at once.
func (h *Harness) TurnMCPServer(name string, on bool) error {
	defer h.serversChanged()
	return h.servers.Turn(name, on)
}

// maxChecks is how many servers are started at a time.
const maxChecks = 8

// CheckMCPServers reaches the servers that MCPServers gives for folder, or only
// those with these names, and says how that went. They are ended again before it
// returns. What tools they have is kept, so that chats know them from then on. A
// server that is off or not allowed isn't started.
//
// The user's own programs run in an empty folder, and a project's in that of its
// .mcp.json. Each
// has a minute to start, since the first time it may have to be downloaded. The
// error is that of MCPServers, or of ctx if that is done first. What is wrong
// with a server is in its state.
func (h *Harness) CheckMCPServers(ctx context.Context, folder string, names ...string) ([]MCPState, error) {
	ctx, done, err := h.checking(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	states, err := h.MCPServers(folder)
	for _, name := range names {
		if !slices.ContainsFunc(states, func(s MCPState) bool { return s.Server.Name == name }) {
			return nil, errors.Join(fmt.Errorf("there is no server %q", brief(name)), err)
		}
	}
	if len(names) > 0 {
		states = slices.DeleteFunc(states, func(s MCPState) bool { return !slices.Contains(names, s.Server.Name) })
	}
	turns := make(chan struct{}, maxChecks)
	var checks sync.WaitGroup
	for i := range states {
		state := &states[i]
		if state.How != MCPNotChecked {
			continue
		}
		checks.Go(func() {
			turns <- struct{}{}
			defer func() { <-turns }()
			state.How, state.Err = MCPFailed, errFault // if it panics
			h.protect("", func() { h.check(ctx, folder, state) })
		})
	}
	checks.Wait()
	if ctx.Err() != nil {
		err = context.Cause(ctx)
	}
	return states, err
}

// checking gives a context for a check that Close ends too, with ErrClosed, and
// what is to be called when the check is over: Close waits for that.
func (h *Harness) checking(ctx context.Context) (context.Context, func(), error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, nil, ErrClosed
	}
	h.checks.Add(1)
	ctx, end := context.WithCancelCause(ctx)
	go func() {
		select {
		case <-h.over:
			end(ErrClosed)
		case <-ctx.Done():
		}
	}()
	return ctx, func() {
		end(nil)
		h.checks.Done()
	}, nil
}

// check reaches one server and ends it again.
func (h *Harness) check(ctx context.Context, folder string, state *MCPState) {
	fail := func(err error) {
		state.How, state.Err = MCPFailed, err
		if _, ok := errors.AsType[*SignInError](err); ok {
			state.How = MCPNeedsSignIn
		}
	}
	server := state.Server
	if !state.Project && server.Kind == MCPLocal {
		empty, err := os.MkdirTemp("", "deshi-check-")
		if err != nil {
			fail(err)
			return
		}
		defer func() { _ = os.RemoveAll(empty) }()
		folder = empty
	}
	conn, err := h.connect(ctx, server, h.config.Env(""), folder, nil)
	if err != nil {
		fail(err)
		return
	}
	defer conn.Close()
	h.keepTools(server, conn)
	var o offer
	o.know(listOf(conn))
	state.How, state.Tools, state.Err = MCPOK, o.tools, nil
}
