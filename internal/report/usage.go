package report

import "github.com/afrase/deshi/internal/log"

// Usage counts tokens. Input is without what was read from the cache or
// written to it.
type Usage struct {
	// Estimate is separate from Cost, which is only what a server reported.
	// PriceSource is "user", "listed" (by the server, with its models) or "catalog"
	// for an estimate, even one of zero.
	Estimate    float64 `json:"estimate,omitempty"`
	PriceSource string  `json:"price_source,omitempty"`
	Free        bool    `json:"free,omitempty"` // the server explicitly reported zero
	// Model is what the server calls the model that answered, if it isn't the one
	// that was asked for: that may be an alias.
	Model string `json:"model,omitempty"`

	Input          int64 `json:"input"`
	CacheRead      int64 `json:"cache_read"`
	CacheWrite     int64 `json:"cache_write"`
	CacheWriteHour int64 `json:"cache_write_1h,omitempty"` // the part of CacheWrite that is kept for an hour
	Output         int64 `json:"output"`

	Thinking int64   `json:"thinking,omitempty"` // the part of Output that was thinking; 0 if not said
	Cost     float64 `json:"cost,omitempty"`     // 0 if the server said none
}

// AddUsage adds the counts and costs of one reply to a running total.
func AddUsage(u *Usage, more *log.Usage) {
	if more == nil {
		return
	}
	u.Input += more.Input
	u.CacheRead += more.CacheRead
	u.CacheWrite += more.CacheWrite
	u.CacheWriteHour += more.CacheWriteHour
	u.Output += more.Output
	u.Thinking += more.Thinking
	u.Cost += more.Cost
	u.Estimate += more.Estimate
}
