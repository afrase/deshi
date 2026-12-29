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
	// CacheWriteHour is for what is kept for an hour. nil is twice Input, which is the
	// rule of the API that has it. Hardly a list says it.
	CacheWriteHour *float64 `json:"cache_write_1h,omitempty"`
	Output         *float64 `json:"output,omitempty"`
}

// Hour gives the rate for what is kept in the cache for an hour, nil if it is unknown.
// Where writing is free or has no known price, neither has this.
func (p *Prices) Hour() *float64 {
	switch {
	case p.CacheWriteHour != nil:
		return p.CacheWriteHour
	case p.CacheWrite == nil || *p.CacheWrite == 0:
		return p.CacheWrite
	case p.Input == nil:
		return nil
	default:
		return new(2 * *p.Input)
	}
}

// Check keeps a malformed price from making the chat unwritable.
func (p *Prices) Check() error {
	if p != nil {
		for _, rate := range []*float64{p.Input, p.CacheRead, p.CacheWrite, p.CacheWriteHour, p.Output} {
			if rate != nil && (*rate < 0 || math.IsNaN(*rate) || math.IsInf(*rate, 0)) {
				return errors.New("a token price must be a nonnegative number")
			}
		}
	}
	return nil
}
