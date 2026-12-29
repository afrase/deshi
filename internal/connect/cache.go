package connect

import "fmt"

// Cache is how long a server is asked to keep a chat for the next request. Each request
// that reads it starts the time anew.
type Cache string

// The two that the Messages API has. The hour costs more to write. It is worth that if
// the user comes back to a chat after more than five minutes now and then, as all of it
// is written again else.
const (
	CacheMinutes Cache = "5m"
	CacheHour    Cache = "1h"
)

// Check says no to any other. "" is no word on it.
func (c Cache) Check() error {
	switch c {
	case "", CacheMinutes, CacheHour:
		return nil
	default:
		return fmt.Errorf("a chat can be cached for %q or %q, not for %q", CacheMinutes, CacheHour, string(c))
	}
}
