package connect

import (
	"errors"
	"math"
)

// Prices are USD per million tokens. A missing rate is unknown, even if
// another kind of token has a price. A pointer to zero means free.
type Prices struct {
	Input      *float64 `json:"input,omitempty"`
	CacheRead  *float64 `json:"cache_read,omitempty"`
	CacheWrite *float64 `json:"cache_write,omitempty"`
	Output     *float64 `json:"output,omitempty"`
}

// Check keeps a malformed price from making the chat unwritable.
func (p *Prices) Check() error {
	if p != nil {
		for _, rate := range []*float64{p.Input, p.CacheRead, p.CacheWrite, p.Output} {
			if rate != nil && (*rate < 0 || math.IsNaN(*rate) || math.IsInf(*rate, 0)) {
				return errors.New("a token price must be a nonnegative number")
			}
		}
	}
	return nil
}
