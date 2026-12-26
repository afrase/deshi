package deshi

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"net/http"
	"path/filepath"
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

// unreachable goes between the name of a server at an address and why it can't be
// used.
const unreachable = " can't be reached: "

func troubled(server servers.Server, err error, between string) error {
	what := between + err.Error()
	if between == unreachable { // it may say so itself
		what = between + strings.TrimPrefix(err.Error(), client.Unreachable)
	}
	wrong, ok := errors.AsType[*client.Error](err)
	if !ok {
		return &serverError{server.Name, what, err}
	}
	var more []string
	if wrong.Status == http.StatusForbidden {
		more = signin.WantsMore(wrong.Challenge)
	}
	switch {
	case !wrong.WantsSignIn() && more == nil:
		return &serverError{server.Name, what, err}
	case server.SignsIn():
		return &SignInError{
			Server: server.Name, Scopes: more, Said: wrong.Said, cause: err,
			Keyed: !signin.Offers(wrong.Challenge) && (len(server.Headers) > 0 || strings.Contains(server.URL, "?")),
		}
	case more != nil:
		return &serverError{server.Name, what, err}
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

// projectVariable has the folder that a server is for. Other agents set it too, so
// servers and the files of projects count on it.
const projectVariable = "CLAUDE_PROJECT_DIR"

// projectFolder gives the folder of the .mcp.json that a server is from, or "" for
// one of the user's own.
func (h *Harness) projectFolder(entry servers.Server) string {
	if entry.Source == "" || entry.Source == h.servers.Path() {
		return ""
	}
	return filepath.Dir(entry.Source)
}

// projectEnv is what the variables in an entry are taken from. That of a project
// can name its folder.
func (h *Harness) projectEnv(entry servers.Server, env []string) []string {
	folder := h.projectFolder(entry)
	if folder == "" {
		return env
	}
	return append(slices.Clone(env), projectVariable+"="+folder)
}

// connect reaches a server that is written down as entry. A program of the user's
// own runs in folder, an absolute path. A project's runs where its .mcp.json is,
// also for a chat in a folder below: else a path in it would mean something else
// in each. If the user has signed in, that goes with it.
func (h *Harness) connect(ctx context.Context, entry servers.Server, env []string, folder string, changed func()) (*client.Client, error) {
	filled, err := entry.Fill(h.projectEnv(entry, env))
	if err != nil {
		return nil, &serverError{entry.Name, " can't be used: " + err.Error(), err}
	}
	config := configFor(filled)
	config.Changed = changed
	config.Left = func(tool string) {
		h.config.Log.Warn("a tool is left out, since its name has a key of the server in it", "server", entry.Name, "tool", tool)
	}
	between := unreachable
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
		config.Dir = cmp.Or(h.projectFolder(entry), folder)
		config.Env = append(slices.Clone(env), projectVariable+"="+config.Dir)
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
