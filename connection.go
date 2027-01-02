package deshi

import (
	"context"

	"github.com/afrase/deshi/internal/connect"
)

type (
	// Connection is a server and how to use it. Address returns the base URL
	// without trailing slashes. For Chat Completions, Reasoning can name a
	// custom field, "" to keep the original fields or "none" to omit them.
	// Standard message fields such as content and tool_calls are reserved.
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
type Options struct {
	Connection, Model string
	Effort            string // "" is the server's default
}

// Connections gives all connections. One that somebody broke by editing the
// file is left out, and the error says why; the others are there beside it.
func (h *Harness) Connections() ([]Connection, error) {
	return h.core.Connections()
}

// SaveConnection adds a connection or changes the one of its name. If its
// address is on another host than before, the key has to be set again.
func (h *Harness) SaveConnection(c Connection) error {
	return h.core.SaveConnection(c)
}

// SetKey keeps the key of a connection in the system's own store. Nothing
// gives it back.
func (h *Harness) SetKey(connection string, key []byte) error {
	return h.core.SetKey(connection, key)
}

// DeleteConnection removes a connection and its key, or signs out of its account.
func (h *Harness) DeleteConnection(name string) error {
	return h.core.DeleteConnection(name)
}

// Models gives the models of a connection as its server last listed them, and
// those that only the user has said something of, with what is known of each. It
// asks no server, so a host can call it whenever it shows them. Of a model of
// which nobody has named an effort Efforts is nil, or with Config.Catalog what most
// models take, from FromOthers. Options takes any effort all the same.
func (h *Harness) Models(connection string) ([]Model, error) {
	return h.core.Models(connection)
}

// Refresh asks the server for its models. On success it replaces the saved
// list and clears what the harness learned from refusals. Server errors have
// type *Error. Some servers list models even without a valid key.
//
// If the connection has a saved list of usable models for this address,
// Refresh rejects a list with none. It also rejects incomplete replies that
// would lose saved models or details. In these cases Refresh returns nil and
// an *Error of KindBroken. The harness keeps the list and what it learned
// from refusals. Call Models to read the saved list.
//
// Refresh compares lists only for the same credential revision. SaveConnection
// changes the revision when KeyEnv or Headers changes. While KeyEnv supplies
// the key, neither SetKey nor a change to the variable's value affects the
// revision. Otherwise SetKey treats a stored key as new unless it matches
// the cached key. Older versions do not track revisions.
//
// The list is asked for as clients of OpenAI's APIs do it and, if that gives
// none or leaves something out, as those of Anthropic's do. What is still missing
// is looked for in /v1/model/info and /model_group/info, where LiteLLM's proxy
// has it. That takes a few seconds at most, and the longest reply is then no more
// than a quarter of the window. Servers can omit both endpoints.
//
// With Config.Catalog the public list is fetched beside it, if the copy is over a
// day old, and not again for some minutes if that fails. Refresh never fails for it,
// and waits for it only if there is no copy at all, a few seconds at most. If it
// takes longer it still goes on, and Models has what comes of it. WaitForCatalog is
// for a program that ends before that.
func (h *Harness) Refresh(ctx context.Context, connection string) ([]Model, error) {
	return h.core.Refresh(ctx, connection)
}

// RefreshCatalog fetches the public list if its copy is over a day old, as a Refresh
// does, and waits for it. It asks no server for its models, so a program can call it
// in the background as it starts, for connections that have been there for long.
func (h *Harness) RefreshCatalog(ctx context.Context) error {
	return h.core.RefreshCatalog(ctx)
}

// WaitForCatalog waits until the public list has come, if a Refresh has asked for it,
// and says why it couldn't be fetched the last time. It is for a program that ends
// after a Refresh, since Close gives up a request that still runs. Any other has the
// list with the next Models.
func (h *Harness) WaitForCatalog(ctx context.Context) error {
	return h.core.WaitForCatalog(ctx)
}

// CatalogEstimator reads the cached public list without fetching it. It returns
// nil if the list is disabled or absent. The function it returns is safe for
// concurrent use, does no I/O and never checks Config.UseCatalog again. The host
// must stop using it on opt-out and take a new snapshot after a refresh.
//
// Estimates use the maker's API rates in USD for a bare model ID or MAKER/MODEL.
// The four token counts are disjoint, as in Usage. All that was written to the cache
// is taken to be kept for five minutes. Missing rates for any tokens used, negative
// counts or no tokens give ok false. A known zero price gives ok true.
func (h *Harness) CatalogEstimator() func(model string, input, output, cacheRead, cacheWrite int64) (usd float64, ok bool) {
	return h.core.CatalogEstimator()
}
