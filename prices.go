package deshi

import (
	"math"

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
func (h *Harness) price(u *log.Usage, c Connection, id string) {
	if u == nil {
		return
	}
	if u.Model == id || len(u.Model) > maxServed {
		u.Model = ""
	}
	if u.Cost > 0 || u.Free {
		return
	}
	p, source := h.prices(c, id, u.Model)
	if p == nil {
		return
	}
	var total float64
	for _, part := range []struct {
		n    int64
		rate *float64
	}{
		{u.Input, p.Input}, {u.Output, p.Output}, {u.CacheRead, p.CacheRead}, {u.CacheWrite, p.CacheWrite},
	} {
		if part.n == 0 {
			continue
		}
		if part.rate == nil || part.n < 0 {
			return
		}
		total += float64(part.n) * *part.rate
	}
	if !math.IsInf(total, 0) && !math.IsNaN(total) {
		u.Estimate, u.PriceSource = total/1_000_000, source
	}
}

// prices are the user's, else those the server lists, else the public list's: for the
// model that the server says it was (served), else for the one that was asked for.
// Which model an alias stands for is never guessed: without a word of the server the
// price stays unknown.
func (h *Harness) prices(c Connection, id, served string) (*connect.Prices, string) {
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
	if c.Account != "" { // a plan isn't paid by the token
		return nil, ""
	}
	list := h.publicList()
	if list == nil {
		return nil, ""
	}
	// What the provider itself takes comes before what the maker of a model does.
	here, at := list.Here(c.Address()), list.At(c.Address())
	names := []string{id}
	if served != "" {
		names = []string{served, id}
	}
	for _, name := range names {
		if e, ok := here(name); ok && e.Prices != nil {
			return e.Prices, pricedByCatalog
		}
	}
	for _, name := range names {
		if p := at(name).Prices; p != nil {
			return p, pricedByCatalog
		}
	}
	return nil, ""
}
