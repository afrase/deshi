package deshi

import (
	"math"
	"slices"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/connect"
	"github.com/afrase/deshi/internal/log"
)

// The sources of a price, as log.Usage has them. That of a cost that the server
// reported is "".
const (
	pricedByUser    = "user"
	pricedByServer  = "listed"
	pricedByCatalog = "catalog"
)

// maxServed bounds a name that comes from the server and is kept in the log.
const maxServed = 200

// price records the estimate with the reply, before it can become a void
// try or a compaction. A later price change never reprices earlier requests.
func (h *Harness) price(u *log.Usage, c Connection, o log.Options) {
	if u == nil {
		return
	}
	id := o.Model
	// Only the Messages API counts what is kept for an hour apart. Over the others the
	// server took the request with it.
	if API(o.API) != APIMessages && o.Cache == string(CacheHour) && !slices.ContainsFunc(o.Without, isOfCache) {
		u.CacheWriteHour = u.CacheWrite
	}
	if u.Model == id || len(u.Model) > maxServed {
		u.Model = ""
	}
	if u.Cost > 0 || u.Free {
		return
	}
	p, source := h.prices(c, id, u.Model)
	if usd, ok := estimate(p, u.Input, u.Output, u.CacheRead, u.CacheWrite, u.CacheWriteHour); ok {
		u.Estimate, u.PriceSource = usd, source
	}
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
	list := h.publicList()
	if list == nil {
		return nil
	}
	return func(model string, input, output, cacheRead, cacheWrite int64) (float64, bool) {
		return estimate(list.Prices(model), input, output, cacheRead, cacheWrite, 0)
	}
}

// cachePrices says whether anybody has a price for reading from a model's cache, and
// for writing to it. One for reading alone shows that the model caches a chat unasked.
// A list may have forgotten the other, and then each request would cost the whole chat
// again. So all of the lists are looked at, and where none has a price for reading the
// server is asked to cache: if it doesn't take that, it costs one more request, and only
// once.
func (h *Harness) cachePrices(c Connection, l connect.Listing, m Model) (reads, writes bool) {
	all := []*Prices{c.Models[m.ID].Prices, m.Prices}
	if l.Public != nil {
		all = append(all, l.Public(m.ID).Prices)
	}
	if list := h.publicList(); list != nil {
		all = append(all, list.Prices(m.ID)) // the maker's, beside those at this address
	}
	for _, p := range all {
		if p != nil && p.Check() == nil {
			reads = reads || p.CacheRead != nil
			writes = writes || p.CacheWrite != nil && *p.CacheWrite > 0
		}
	}
	return reads, writes
}

// isOfCache says whether a field is one without which nothing is kept for an hour.
func isOfCache(field string) bool { return field == api.CacheMark || field == api.CacheTTL }

// estimate takes hour as a part of cacheWrite.
func estimate(p *Prices, input, output, cacheRead, cacheWrite, hour int64) (float64, bool) {
	if p == nil || p.Check() != nil {
		return 0, false
	}
	var total float64
	used := false
	for _, part := range []struct {
		n    int64
		rate *float64
	}{
		{input, p.Input}, {output, p.Output}, {cacheRead, p.CacheRead}, {cacheWrite - hour, p.CacheWrite}, {hour, p.Hour()},
	} {
		if part.n == 0 {
			continue
		}
		if part.rate == nil || part.n < 0 {
			return 0, false
		}
		used = true
		total += float64(part.n) * *part.rate
	}
	if !used || math.IsInf(total, 0) || math.IsNaN(total) {
		return 0, false
	}
	return total / 1_000_000, true
}

// prices are the user's, else those the server lists, else the public list's: for the
// model that the server says it was (served), else for the one that was asked for.
// Which model an alias stands for is never guessed: without a word of the server the
// price stays unknown.
func (h *Harness) prices(c Connection, id, served string) (*Prices, string) {
	if p := c.Models[id].Prices; p != nil {
		return p, pricedByUser
	}
	if l, err := h.connections.Listing(c); err == nil {
		for _, m := range l.Models {
			if m.ID == id && m.Prices.Check() == nil && m.Prices != nil {
				return m.Prices, pricedByServer
			}
		}
	}
	list := h.publicList()
	if list == nil {
		return nil, ""
	}
	names := []string{id}
	if served != "" {
		names = []string{served, id}
	}
	// A plan may list zero at its own address. Estimate what the API would
	// cost instead. For a key, the provider's own prices still come first.
	if c.Account == "" {
		here := list.Here(c.Address())
		for _, name := range names {
			if e, ok := here(name); ok && e.Prices != nil {
				return e.Prices, pricedByCatalog
			}
		}
	}
	for _, name := range names {
		if p := list.Prices(name); p != nil {
			return p, pricedByCatalog
		}
	}
	return nil, ""
}
