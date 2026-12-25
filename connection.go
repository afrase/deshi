package deshi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/api/messages"
	"github.com/afrase/deshi/internal/connect"
	"github.com/afrase/deshi/internal/keys"
	"github.com/afrase/deshi/internal/log"
)

type (
	// Connection is a server and how to use it.
	Connection = connect.Connection
	// API is a way to speak to a server.
	API = connect.API
	// Model is a model that a connection has.
	Model = connect.Model
	// Limits are what is known of a model's size, in tokens. 0 is unknown.
	Limits = connect.Limits
)

// The three APIs. Only the first one can be used so far.
const (
	APIMessages  = connect.Messages  // Anthropic Messages
	APIResponses = connect.Responses // OpenAI Responses
	APIChat      = connect.Chat      // OpenAI Chat Completions
)

// Options pick the model that is asked.
type Options struct {
	Connection, Model string
	Effort            string // "" is the server's default
}

// Connections gives all connections. One that somebody broke by editing the
// file is left out, and the error says why; the others are there beside it.
func (h *Harness) Connections() ([]Connection, error) { return h.connections.List() }

// SaveConnection adds a connection or changes the one of its name. If its
// address is on another host than before, the key has to be set again.
func (h *Harness) SaveConnection(c Connection) error {
	if err := spoken(c.API); err != nil {
		return err
	}
	return h.connections.Save(c)
}

// SetKey keeps the key of a connection in the system's own store. Nothing
// gives it back.
func (h *Harness) SetKey(connection string, key []byte) error {
	return h.connections.SetKey(connection, key)
}

// DeleteConnection removes a connection and its key.
func (h *Harness) DeleteConnection(name string) error { return h.connections.Delete(name) }

// Models gives the models of a connection as its server last listed them, and
// those that only its Limits name. It asks no server. Of a model whose server
// said nothing of efforts it gives all that the API has, but for those that the
// server has refused since New or since the last Refresh.
func (h *Harness) Models(connection string) ([]Model, error) {
	c, err := h.connections.Get(connection)
	if err != nil {
		return nil, err
	}
	return h.models(c)
}

func (h *Harness) models(c Connection) ([]Model, error) {
	models, err := h.connections.Models(c)
	for i := range models {
		h.fill(c, &models[i])
	}
	return models, err
}

// Refresh asks the server of a connection for its models and keeps the list.
// So it also tells whether the address and the key are right. An error of
// the server is an *Error.
//
// If the list has a model without its window, and is not the API vendor's own,
// the server is also asked for /v1/model/info and /model_group/info, where
// LiteLLM's proxy has the limits. That takes a few seconds at most and only adds
// what the list left out, but the longest reply is then no more than a quarter of
// the window. If nothing comes of it the list stands as it is.
func (h *Harness) Refresh(ctx context.Context, connection string) ([]Model, error) {
	c, err := h.connections.Get(connection)
	if err != nil {
		return nil, err
	}
	adapter, err := h.adapter(ctx, c, "")
	if err != nil {
		return nil, public(err)
	}
	listed, err := adapter.Models(ctx)
	if err != nil {
		return nil, public(err)
	}
	models := make([]Model, len(listed))
	for i, m := range listed {
		models[i] = Model{ID: m.ID, Name: m.Name, Limits: Limits{Window: m.Window, Output: m.Output}, Adaptive: m.Adaptive, Efforts: m.Efforts}
	}
	if err := h.connections.SaveModels(c, models); err != nil {
		return nil, err
	}
	h.refused.forget(c)
	return h.models(c)
}

// public gives an error of a server its public type.
func public(err error) error {
	if _, ok := errors.AsType[*api.Error](err); ok {
		return errorOf(logged(err))
	}
	return err
}

// spoken says no to an API that has no adapter yet.
func spoken(a API) error {
	if a == APIResponses || a == APIChat {
		return fmt.Errorf("this version can't speak the API %q yet, only %q", a, APIMessages)
	}
	return nil
}

// adapter makes what speaks to a connection, with its key, for a chat or for
// none.
func (h *Harness) adapter(ctx context.Context, c Connection, session string) (api.Adapter, error) {
	if err := spoken(c.API); err != nil {
		return nil, err
	}
	env := h.config.Env(session)
	key, err := h.key(ctx, c, env)
	if err != nil {
		return nil, err
	}
	return messages.New(api.Connection{
		URL: c.Address(), Key: key, Session: session, Headers: c.Headers, Env: env, Extra: c.Extra, Silence: c.Silence, HTTP: h.config.HTTP,
	}), nil
}

// key gives the key of a connection. "" is for a server that may need none.
func (h *Harness) key(ctx context.Context, c Connection, env []string) (string, error) {
	if c.KeyEnv != "" {
		for _, e := range slices.Backward(env) { // the last one counts, as for a command
			if value, ok := strings.CutPrefix(e, c.KeyEnv+"="); ok && strings.TrimSpace(value) != "" {
				return strings.TrimSpace(value), nil
			}
		}
		return "", &api.Error{Kind: api.NoKey, Message: "the variable " + c.KeyEnv + " is not set"}
	}
	key, err := h.connections.Key(ctx, c)
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case errors.Is(err, keys.ErrNotFound):
		return "", &api.Error{Kind: api.NoKey, Message: fmt.Sprintf("the key of the connection %q is gone from the system's store: set it again", c.Name)}
	case err != nil:
		return "", &api.Error{Kind: api.KeyStore, Message: err.Error()}
	case len(key) == 0 && c.BaseURL == "" && len(c.Headers) == 0: // the vendor's own address wants one
		return "", &api.Error{Kind: api.NoKey, Message: fmt.Sprintf("the connection %q has no key", c.Name)}
	}
	return string(key), nil
}

// resolve gives the picked connection, and the pick with what is known of the
// model, as a chat keeps it.
func (h *Harness) resolve(o Options) (Connection, log.Options, error) {
	if o.Model == "" {
		return Connection{}, log.Options{}, errors.New("no model is picked")
	}
	c, err := h.connections.Get(o.Connection)
	if err != nil {
		return Connection{}, log.Options{}, err
	}
	models, err := h.models(c)
	if err != nil {
		return Connection{}, log.Options{}, err
	}
	m := Model{ID: o.Model}
	if i := slices.IndexFunc(models, func(m Model) bool { return m.ID == o.Model }); i >= 0 {
		m = models[i]
	} else {
		h.fill(c, &m)
	}
	picked := log.Options{
		Connection: o.Connection, API: string(c.API), URL: c.Address(), Model: o.Model, Effort: o.Effort,
		Window: m.Limits.Window, Output: m.Limits.Output,
	}
	if m.Listed {
		picked.Efforts = m.Efforts
	}
	if m.Adaptive != nil {
		picked.Adaptive = *m.Adaptive
	} else if mayTry(c) {
		picked.Adaptive, picked.Unsure = true, true
	}
	return c, picked, nil
}

// mayTry says whether to ask a model for adaptive thinking of which the server
// doesn't say that it takes it. The vendor's own server does say it. And what
// the user has set for thinking would be mixed with ours.
func mayTry(c Connection) bool {
	var extra map[string]json.RawMessage
	_ = json.Unmarshal(c.Extra, &extra) // it was checked when it was read
	_, set := extra["thinking"]
	return c.API == APIMessages && !messages.Vendors(c.Address()) && !set
}
