package deshi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	client "github.com/afrase/deshi/internal/mcp"
	"github.com/afrase/deshi/internal/mcp/signin"
	"github.com/afrase/deshi/internal/servers"
)

// SignIn has the user sign in to an MCP server in the browser, and returns when
// that is done or has failed. folder and name are as in CheckMCPServers. Every
// chat can use the server from its next call on.
//
// open has to show the user an address, most often in the browser. It is one of
// the server's making, so it must never go through a shell. It begins with
// https://, or with http:// for a server on this machine, and there is no key in
// it. An error of open ends the sign-in. The browser comes back to a port of this
// machine, and the user has five minutes for that. ctx and Close end it sooner.
//
// What comes of it is in the system's key store, for this address of the server
// only. If the store can't take it the error is ErrNotKept, and the user is signed
// in until the program ends.
func (h *Harness) SignIn(ctx context.Context, folder, name string, open func(address string) error) error {
	ctx, done, err := h.checking(ctx)
	if err != nil {
		return err
	}
	defer done()
	entry, err := h.toSignIn(folder, name)
	if err != nil {
		return err
	}
	server, err := entry.Fill(h.projectEnv(entry, h.config.Env("")))
	if err != nil {
		return &serverError{name, " can't be used: " + err.Error(), err}
	}
	if !server.SignsIn() {
		return &serverError{name, " has a header Authorization in its entry, and that comes before a sign-in", nil}
	}
	account, err := h.account(server)
	if err != nil {
		return err
	}
	refused, err := h.challenge(ctx, server)
	if err == nil {
		err = account.SignIn(ctx, refused.Challenge, func(address string) error {
			err := errFault
			h.protect("", func() { err = open(address) })
			return err
		})
	}
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrNotKept):
		return fmt.Errorf("you are signed in to %s, but %w", name, err)
	case ctx.Err() != nil:
		return context.Cause(ctx)
	case errors.Is(err, signin.ErrNone) && refused.Status == 0:
		return &serverError{name, " lets everybody in, and has no sign-in", err}
	case errors.Is(err, signin.ErrNone): // it may want a key, and say so
		return fmt.Errorf("the sign-in to %s failed: %w%s", name, err, itSays(refused.Said))
	default:
		return fmt.Errorf("the sign-in to %s failed: %w", name, err)
	}
}

// SignOut forgets the sign-in to an MCP server, here and in the key store, and
// tells the authorization server if that wants to know. folder and name are as in
// CheckMCPServers. Open chats lose it with their next call. After an error of the
// server it is forgotten all the same, but if the key store can't be read nothing
// changes: the tokens in it are what has to be taken back. That nobody was signed in is no error.
func (h *Harness) SignOut(ctx context.Context, folder, name string) error {
	ctx, done, err := h.checking(ctx)
	if err != nil {
		return err
	}
	defer done()
	entry, err := h.toSignIn(folder, name)
	if err != nil {
		return err
	}
	account, err := h.accountToEnd(entry)
	if err != nil {
		return &serverError{name, " can't be signed out of: " + err.Error(), err}
	}
	if err := account.SignOut(ctx); err != nil {
		return fmt.Errorf("the sign-out from %s: %w", name, err)
	}
	return nil
}

// toSignIn gives the server that a chat in folder has by that name, as it is
// written down.
func (h *Harness) toSignIn(folder, name string) (servers.Server, error) {
	states, err := h.MCPServers(folder)
	named := func(s MCPState) bool { return s.Server.Name == name }
	i := slices.IndexFunc(states, func(s MCPState) bool { return named(s) && s.How != MCPNotAllowed })
	switch {
	case i < 0 && slices.ContainsFunc(states, named):
		return servers.Server{}, &serverError{name, " is a server of the project, and those are not allowed", nil}
	case i < 0:
		return servers.Server{}, errors.Join(fmt.Errorf("there is no server %q", brief(name)), err)
	case states[i].Server.Kind == servers.Local:
		return servers.Server{}, &serverError{name, " is a program on this machine, and has no sign-in: a key for it belongs in its env", nil}
	}
	return states[i].Server, nil
}

// challenge asks a server for nothing in particular without a token, to hear how
// it refuses that. Without a Status it doesn't.
func (h *Harness) challenge(ctx context.Context, server servers.Server) (refused client.Error, err error) {
	conn, err := client.Connect(ctx, configFor(server))
	if err == nil {
		conn.Close()
		return client.Error{}, nil
	}
	if wrong, ok := errors.AsType[*client.Error](err); ok && (wrong.WantsSignIn() || wrong.Status == http.StatusForbidden) {
		return *wrong, nil
	}
	return client.Error{}, err
}

// account gives the sign-in to a server, which was filled. All chats share it.
func (h *Harness) account(server servers.Server) (*signin.Account, error) {
	name, err := h.servers.Account(server)
	if err != nil {
		return nil, err
	}
	now := signin.Server{
		URL: server.URL, Headers: server.Headers, ClientID: server.OAuth.ClientID, ClientSecret: server.OAuth.ClientSecret,
		Port: server.OAuth.CallbackPort, MetadataURL: server.OAuth.MetadataURL, Scopes: strings.Fields(server.OAuth.Scopes),
		Secrets: configFor(server).Hidden(),
	}
	account := h.accountNamed(name, now)
	account.Meet(now)
	return account, nil
}

// accountOf gives the sign-in to a server as it is written down. The account is
// for the address alone, so nothing else of the entry has to be right.
func (h *Harness) accountOf(entry servers.Server) (*signin.Account, error) {
	server, err := entry.FillURL(h.projectEnv(entry, h.config.Env("")))
	if err != nil {
		return nil, err
	}
	name, err := h.servers.Account(server)
	if err != nil {
		return nil, err
	}
	return h.accountNamed(name, signin.Server{URL: server.URL, Secrets: client.Config{URL: server.URL, Secrets: server.Secrets()}.Hidden()}), nil
}

// accountToEnd gives the sign-in with all that the server wants to see in a
// request. A variable that is not set must not keep anybody from signing out.
func (h *Harness) accountToEnd(entry servers.Server) (*signin.Account, error) {
	if server, err := entry.Fill(h.projectEnv(entry, h.config.Env(""))); err == nil {
		return h.account(server)
	}
	return h.accountOf(entry)
}

// accountNamed gives the one of that name. server is for one that is new here.
func (h *Harness) accountNamed(name string, server signin.Server) *signin.Account {
	h.mu.Lock()
	defer h.mu.Unlock()
	account := h.accounts[name]
	if account == nil {
		host := signin.Host{Keys: h.keys, Folder: h.config.Home, HTTP: h.config.HTTP, Log: h.config.Log, Run: h.background}
		account = signin.NewAccount(host, name, server)
		h.accounts[name] = account
	}
	return account
}

// background runs f so that Close waits for it. It says no after Close.
func (h *Harness) background(f func()) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return false
	}
	h.checks.Go(func() { h.protect("", f) })
	return true
}

func (h *Harness) signedIn(server servers.Server) bool {
	if !server.SignsIn() {
		return false
	}
	account, err := h.accountOf(server)
	return err == nil && account.SignedIn()
}

// findAccount gives the sign-in to a server by its name in a file, or nil if it
// can't have one. An error says that nobody knows which it is.
type findAccount func(name string) (*signin.Account, error)

// ownAccount is the findAccount for the user's own servers.
func (h *Harness) ownAccount(name string) (*signin.Account, error) {
	all, _ := h.servers.List() // whoever changes the file says what is wrong with it
	return h.accountIn(all, name)
}

func (h *Harness) accountIn(all []servers.Server, name string) (*signin.Account, error) {
	i := slices.IndexFunc(all, func(s servers.Server) bool { return s.Name == name })
	if i < 0 || all[i].Kind == servers.Local || all[i].URL == "" {
		return nil, nil //nolint:nilnil // that there is none is no error
	}
	return h.accountOf(all[i])
}

// forgetSignIn is for a server that is gone, so a failure is no reason to stop.
func (h *Harness) forgetSignIn(account *signin.Account, server string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := account.Forget(ctx); err != nil {
		h.config.Log.Warn("the sign-in to a server that is gone could not be removed", "server", server, "error", err)
	}
}
