package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/api/completions"
	"github.com/afrase/deshi/internal/api/messages"
	"github.com/afrase/deshi/internal/api/responses"
	"github.com/afrase/deshi/internal/attempt"
	"github.com/afrase/deshi/internal/connect"
	"github.com/afrase/deshi/internal/keys"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

type (
	// Connection is a model server and how to use it.
	Connection = connect.Connection
	// API is a way to speak to a server.
	API = connect.API
	// Model is a model that a connection has.
	Model = connect.Model
	// Limits are what is known of a model's size, in tokens. 0 is unknown.
	Limits = connect.Limits
	// Said is what the user says of a model. It comes before all that a server says.
	Said = connect.Said
	// Prices are USD per million tokens for estimates when the server gives no cost.
	Prices = connect.Prices
	// Cache is how long a server is asked to keep a chat for the next request. The hour
	// costs more to write.
	Cache = connect.Cache
	// Source is who said something of a model.
	Source = connect.Source
)

// The sources.
const (
	FromNobody  = connect.FromNobody  // an API is a guess then, and an effort can only be typed
	FromUser    = connect.FromUser    // of efforts: and nobody else
	FromServer  = connect.FromServer  // in what it says of its models
	FromRefusal = connect.FromRefusal // of something else, as another effort
	FromCatalog = connect.FromCatalog // the public list of Config.Catalog says so
	FromOthers  = connect.FromOthers  // of efforts: only what most models of that list take, not confirmed for this one
)

// The three APIs.
const (
	APIMessages  = connect.Messages  // Anthropic Messages
	APIResponses = connect.Responses // OpenAI Responses
	APIChat      = connect.Chat      // OpenAI Chat Completions
)

// The times for which a chat can be cached.
const (
	CacheMinutes = connect.CacheMinutes // five, the least
	CacheHour    = connect.CacheHour
)

// Options pick the model that is asked.
type Options = attempt.Pick

// Connections gives all connections. One that somebody broke by editing the
// file is left out, and the error says why; the others are there beside it.
func (h *Harness) Connections() ([]Connection, error) { return h.connections.List() }

// SaveConnection adds a connection or changes the one of its name. If its
// address is on another host than before, the key has to be set again.
func (h *Harness) SaveConnection(c Connection) error {
	if err := h.checkAccount(c); err != nil {
		return err
	}
	return h.connections.Save(c)
}

// SetKey keeps the key of a connection in the system's own store. Nothing
// gives it back.
func (h *Harness) SetKey(connection string, key []byte) error {
	if c, err := h.connections.Get(connection); err == nil && c.Account != "" {
		return fmt.Errorf("the connection %q uses an account and takes no key", connection)
	}
	return h.connections.SetKey(connection, key)
}

// DeleteConnection removes a connection and its key, or signs out of its account.
func (h *Harness) DeleteConnection(name string) error {
	if err := h.forgetAccount(name); err != nil {
		return err
	}
	return h.connections.Delete(name)
}

// Models combines the saved listing with what the user and the catalog say.
func (h *Harness) Models(connection string) ([]Model, error) {
	c, err := h.connections.Get(connection)
	if err != nil {
		return nil, err
	}
	return h.models(c)
}

func (h *Harness) models(c Connection) ([]Model, error) {
	l, err := h.Listing(c)
	if err != nil {
		return nil, err
	}
	models := make([]Model, len(l.Models))
	for i, m := range l.Models {
		models[i] = h.known(c, l, m.ID, "")
	}
	return models, nil
}

// Refresh replaces the saved model list and what was learned from refusals.
func (h *Harness) Refresh(ctx context.Context, connection string) ([]Model, error) {
	c, err := h.connections.Get(connection)
	if err != nil {
		return nil, err
	}
	conn, err := h.reach(ctx, c, "", "")
	if err != nil {
		return nil, public(err)
	}
	settle := h.fetchCatalog(ctx)
	listed, err := conn.List(ctx)
	if err != nil {
		return nil, public(err)
	}
	// Not every list needs a key, so it is no proof of how the key has to go.
	if conn.Key != "" && conn.KeyForm == connect.KeyHeader {
		listed.Key = connect.KeyHeader
	}
	if err := h.connections.SaveListing(c, listed); err != nil {
		if loss, ok := errors.AsType[connect.LossError](err); ok {
			err = &api.Error{Kind: api.Broken, Message: lossWords[loss]}
		}
		return nil, public(err)
	}
	h.refused.forget(c)
	settle()
	return h.models(c)
}

// lossWords explains why deshi kept the previous list. Quoting a refusal
// for extra details could imply that the server refused the list itself.
var lossWords = map[connect.LossError]string{
	connect.ErrLostAll:     "the server listed no usable models. deshi kept the previous list",
	connect.ErrLostModels:  "the model list was incomplete. deshi kept the previous list",
	connect.ErrLostDetails: "some model details were missing. deshi kept the previous list",
}

// public gives an error of a server its public type.
func public(err error) error {
	if _, ok := errors.AsType[*api.Error](err); ok {
		return errorOf(logged(err))
	}
	return err
}

// adapter makes what speaks to a connection over an API, with its key, for a chat
// or for none. title is what the app is called there; "" for the usual name.
func (h *Harness) adapter(ctx context.Context, c Connection, over, session, title string) (api.Adapter, error) {
	conn, err := h.reach(ctx, c, API(over), session)
	if err != nil {
		return nil, err
	}
	conn.Title = title
	switch API(over) {
	case APIResponses:
		return responses.New(conn), nil
	case APIMessages:
		return messages.New(conn), nil
	case APIChat:
		return completions.New(conn), nil
	default: // the log is of a newer version
		return nil, fmt.Errorf("this version can't speak the API %q, only %q", over, connect.Order)
	}
}

// reach gives the way to a server.
func (h *Harness) reach(ctx context.Context, c Connection, over API, session string) (api.Connection, error) {
	env := h.config.Env(session)
	web, err := h.client(c)
	if err != nil {
		return api.Connection{}, err
	}
	key, err := h.key(ctx, c, env)
	if err != nil {
		return api.Connection{}, err
	}
	l, err := h.connections.Listing(c)
	if err != nil {
		return api.Connection{}, err
	}
	conn := api.Connection{
		URL: c.Address(), Root: api.Roots(c.Address())[0], RootKnown: l.Root != nil, Key: key, KeyForm: l.Key,
		Session: session, Headers: c.Headers, Env: env, Extra: c.Extra[over], Reasoning: c.Reasoning, Silence: c.Silence, HTTP: web, Secrets: h.secrets(c),
		Learned: func(form connect.KeyForm, root string) {
			if err := h.connections.Reached(c, form, root); err != nil {
				h.config.Log.Warn("how a server is reached could not be kept", "connection", c.Name, "error", err)
			}
		},
	}
	if l.Root != nil {
		conn.Root = *l.Root
	}
	return conn, nil
}

// key gives the key of a connection. "" is for a server that may need none.
func (h *Harness) key(ctx context.Context, c Connection, env []string) (string, error) {
	if c.Account != "" { // its client brings what it needs
		return "", nil
	}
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
	}
	return string(key), nil
}

func (h *Harness) selection(o Options) (Connection, connect.Listing, error) {
	if o.Model == "" {
		return Connection{}, connect.Listing{}, errors.New("no model is picked")
	}
	c, err := h.connections.Get(o.Connection)
	if err != nil {
		return Connection{}, connect.Listing{}, err
	}
	l, err := h.Listing(c)
	if err != nil {
		return Connection{}, connect.Listing{}, err
	}
	return c, l, nil
}

// resolve gives the picked connection, and the pick with what is known of the
// model, as a chat with these records keeps it. A chat that the same model has
// answered stays with its API unless the user has picked another or the server has
// refused the model over it since: a move costs it the model's reasoning, and so it is
// told also if it was another chat that found it out. One without a reply goes where
// the server or the public list says by now.
func (h *Harness) resolve(o Options, records []log.Record) (Connection, log.Options, error) {
	c, l, err := h.selection(o)
	if err != nil {
		return Connection{}, log.Options{}, err
	}
	_, last, _ := view.Picked(records)
	was := API(last.API)
	same := last.Connection == o.Connection && last.URL == c.Address() && last.Model == o.Model && slices.Contains(connect.Order, was)
	_, from := l.APIsFor(c, o.Model)
	if !same || from == FromUser {
		return c, h.OptionsFor(c, l, o, ""), nil
	}
	refused := l.Found[o.Model][was].No
	if !refused && (from == FromNobody || answered(records, log.By{last.API, last.URL, last.Model})) {
		return c, h.OptionsFor(c, l, o, was), nil
	}
	now := h.OptionsFor(c, l, o, "")
	if refused && now.API != last.API {
		now.Moved = last.API + ": the server has refused the model there before"
	}
	return c, now, nil
}

// answered says whether there is a reply of that model in a chat.
func answered(records []log.Record, by log.By) bool {
	return slices.ContainsFunc(records, func(r log.Record) bool {
		reply, ok := r.Body.(log.Reply)
		return ok && reply.By == by
	})
}

// OptionsFor gives a pick with what is known of the model over that API, or for
// "" over the likeliest.
func (h *Harness) OptionsFor(c Connection, l connect.Listing, o Options, over API) log.Options {
	return h.pick(c, l, o, h.known(c, l, o.Model, over))
}

func (h *Harness) pick(c Connection, l connect.Listing, o Options, m Model) log.Options {
	picked := log.Options{
		Connection: o.Connection, API: string(m.API), URL: c.Address(), Model: o.Model, Effort: o.Effort,
		Window: m.Limits.Window, Output: m.Limits.Output, Without: l.Found[o.Model][m.API].Without,
	}
	// A price for cache writes doesn't mean an OpenAI endpoint accepts
	// cache_control. Only send the Messages field there by request.
	if m.API != APIMessages && c.Cache == "" {
		picked.AutoCache = true
	} else {
		reads, writes := h.cachePrices(c, l, m)
		picked.AutoCache = m.API != APIMessages && reads && !writes
		if c.Cache == CacheHour && !picked.AutoCache || c.Cache == "" && h.config.Cache != CacheMinutes && writes {
			picked.Cache = string(CacheHour)
		}
	}
	if c.Limits[o.Model].Output == 0 {
		picked.Asked = l.Found[o.Model][m.API].Asked
	}
	// What only the user has typed may be wrong.
	if m.EffortsFrom == FromServer && !slices.Contains(c.Models[o.Model].Efforts, o.Effort) {
		picked.Efforts = m.Efforts
	} else if o.Effort != "" && len(m.Efforts) > 0 {
		picked.Choices = m.Efforts
	}
	switch {
	case m.API != APIMessages: // the others think without being asked
	case m.Adaptive != nil:
		picked.Adaptive = *m.Adaptive
	case mayTry(c):
		picked.Adaptive, picked.Unsure = true, true
	}
	return picked
}

// mayTry says whether to ask a model for adaptive thinking of which the server
// doesn't say that it takes it. What the user has set for thinking would be mixed
// with ours.
func mayTry(c Connection) bool {
	var extra map[string]json.RawMessage
	_ = json.Unmarshal(c.Extra[APIMessages], &extra) // it was checked when it was read
	_, set := extra["thinking"]
	return !set
}
