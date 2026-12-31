package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"

	"github.com/afrase/deshi/internal/mcp/signin"
	"github.com/afrase/deshi/internal/notes"
	"github.com/afrase/deshi/internal/servers"
)

type (
	// MCPServer is a saved tool server entry, which may contain keys.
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

// MCPServers merges the saved entries and cached tools without starting a server.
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

// SaveMCPServer updates a user entry, preserving unknown fields.
func (h *Harness) SaveMCPServer(server MCPServer) error {
	defer h.serversChanged()
	server.Err = nil
	return h.changeServer(server.Name, h.ownAccount, func() error { return h.servers.Save(server) })
}

// SaveMCPEntry replaces the entire user entry with the given JSON.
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

// DeleteMCPServer removes a user entry. A project may still need its sign-in.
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

// CheckMCPServers checks the selected servers and updates their saved tool lists.
func (h *Harness) CheckMCPServers(ctx context.Context, folder string, names ...string) ([]MCPState, error) {
	ctx, done, err := h.checking(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	states, err := h.MCPServers(folder)
	for _, name := range names {
		if !slices.ContainsFunc(states, func(s MCPState) bool { return s.Server.Name == name }) {
			return nil, errors.Join(fmt.Errorf("there is no server %q", notes.Brief(name)), err)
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

// checking gives a context for a check, a sign-in or a completion that Close ends
// too, with ErrClosed, and what is to be called when it is over: Close waits for that.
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

// ProjectMCPServers reads the project file even if its servers may not run.
func (h *Harness) ProjectMCPServers(folder string) ([]MCPServer, error) {
	return h.servers.Project(folder, h.user)
}

// SaveProjectMCPEntry replaces an entry in the project file.
func (h *Harness) SaveProjectMCPEntry(folder, name string, entry json.RawMessage) error {
	defer h.serversChanged()
	return h.changeServer(name, h.projectAccount(folder), func() error {
		return h.servers.SaveProjectEntry(folder, h.user, name, entry)
	})
}

// DeleteProjectMCPServer removes an entry from the project file.
func (h *Harness) DeleteProjectMCPServer(folder, name string) error {
	defer h.serversChanged()
	return h.deleteServer(name, h.projectAccount(folder), func() error {
		return h.servers.RemoveProject(folder, h.user, name)
	})
}

// TurnProjectMCPServer changes only this user's setting, not the project file.
func (h *Harness) TurnProjectMCPServer(folder, name string, on bool) error {
	defer h.serversChanged()
	return h.servers.TurnProject(folder, h.user, name, on)
}

// projectAccount is ownAccount for a server in the .mcp.json for folder. It gives
// none that a server of the user's own has too.
func (h *Harness) projectAccount(folder string) findAccount {
	return func(name string) (*signin.Account, error) {
		all, _ := h.servers.Project(folder, h.user) // whoever changes the file says what is wrong with it
		account, err := h.accountIn(all, name)
		if err != nil || account == nil {
			return nil, err
		}
		if own, err := h.ownAccount(name); err == nil && own == account {
			return nil, nil // the entry there still needs it
		}
		return account, nil
	}
}

// accountBut is ownAccount, but gives none that a server has too which chats in
// one of the folders may use from their project.
func (h *Harness) accountBut(folders []string) findAccount {
	return func(name string) (*signin.Account, error) {
		account, err := h.ownAccount(name)
		if err != nil || account == nil {
			return nil, err
		}
		for _, folder := range folders {
			all, _ := h.servers.Project(folder, h.user) // a file that can't be read gives nobody a server
			if theirs, err := h.accountIn(all, name); err == nil && theirs == account && h.projectCounts(folder) {
				return nil, nil
			}
		}
		return account, nil
	}
}
