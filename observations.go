package deshi

import (
	"sync/atomic"
	"time"

	"github.com/afrase/deshi/internal/log"
)

// Connection startup is part of a lookup or a call, never extra time.
// A cancelled lookup can return while the connection is still ending.
type connectionKey struct{}
type connectionTime struct{ count, ms atomic.Int64 }

func (c *connectionTime) start() func() {
	at := time.Now()
	return func() { c.ms.Add(time.Since(at).Milliseconds()); c.count.Add(1) }
}

func (c *connectionTime) record(r *log.Result, lookup int64) {
	r.LookupMS = lookup
	r.Starts = int(c.count.Load())
	r.StartupMS = c.ms.Load()
}
