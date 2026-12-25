package deshi

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"runtime/debug"
	"slices"
	"strings"

	client "github.com/afrase/deshi/internal/mcp"
	"github.com/afrase/deshi/internal/mcp/signin"
	"github.com/afrase/deshi/internal/servers"
)

// serverError is a failure of a server, in words for the user and the model.
type serverError struct {
	server string
	what   string // it goes on from the name
	cause  error
}

func (e *serverError) Error() string { return e.server + e.what }

func (e *serverError) Unwrap() error { return e.cause }

func troubled(server servers.Server, err error, between string) error {
	wrong, ok := errors.AsType[*client.Error](err)
	if !ok {
		return &serverError{server.Name, between + err.Error(), err}
	}
	var more []string
	if wrong.Status == http.StatusForbidden {
		more = signin.WantsMore(wrong.Challenge)
	}
	switch {
	case !wrong.WantsSignIn() && more == nil:
		return &serverError{server.Name, between + err.Error(), err}
	case server.SignsIn():
		return &SignInError{
			Server: server.Name, Scopes: more, Said: wrong.Said, cause: err,
			Keyed: !signin.Offers(wrong.Challenge) && (len(server.Headers) > 0 || strings.Contains(server.URL, "?")),
		}
	case more != nil:
		return &serverError{server.Name, between + err.Error(), err}
	default: // no sign-in would change that
		return &serverError{server.Name, " did not take the key in its headers (HTTP 401)" + itSays(wrong.Said), err}
	}
}

// configFor says how to reach a server that was filled.
func configFor(server servers.Server) client.Config {
	return client.Config{
		Client: "deshi", Version: version(), Command: server.Command, Args: server.Args,
		URL: server.URL, Headers: server.Headers, Secrets: server.Secrets(),
	}
}

// connect reaches a server that is written down as entry. A program runs in
// folder, an absolute path. If the user has signed in, that goes with it.
func (h *Harness) connect(ctx context.Context, entry servers.Server, env []string, folder string, changed func()) (*client.Client, error) {
	filled, err := entry.Fill(env)
	if err != nil {
		return nil, &serverError{entry.Name, " can't be used: " + err.Error(), err}
	}
	config := configFor(filled)
	config.Changed = changed
	between := " can't be reached: "
	if filled.Kind == servers.Remote {
		if filled.SignsIn() {
			if account, err := h.account(filled); err != nil { // it may need no sign-in
				h.config.Log.Warn("the sign-in to a tool server can't be used", "server", entry.Name, "error", err)
			} else {
				account.Load(ctx)
				config.Wrap, config.Clean = account.Wrap, account.Clean
			}
		}
	} else {
		between = " did not start: "
		config.Dir, config.Env = folder, slices.Clone(env)
		for _, name := range slices.Sorted(maps.Keys(filled.Env)) {
			config.Env = append(config.Env, name+"="+filled.Env[name])
		}
	}
	conn, err := client.Connect(ctx, config)
	if err != nil {
		return nil, troubled(entry, err, between)
	}
	return conn, nil
}

// version is that of this library in the program, as a server is told it.
func version() string {
	const path = "github.com/afrase/deshi"
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	for _, m := range append(info.Deps, &info.Main) {
		if m.Path == path && m.Version != "" {
			return m.Version
		}
	}
	return "unknown"
}
