package deshi

import (
	"math"

	"github.com/afrase/deshi/internal/log"
)

// price records the estimate with the reply, before it can become a void
// try or a compaction. A later price change never reprices earlier requests.
func (h *Harness) price(u *log.Usage, c Connection, id string) {
	if u == nil || u.Cost > 0 || u.Free {
		return
	}
	p, source := c.Models[id].Prices, FromUser
	if p == nil && c.Account == "" { // a plan isn't paid by the token
		if list := h.publicList(); list != nil {
			p, source = list.At(c.Address())(id).Prices, FromCatalog
		}
	}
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
		u.Estimate, u.PriceSource = total/1_000_000, string(source)
	}
}
