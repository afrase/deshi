package api

import (
	"errors"
	"math/rand/v2"
	"time"
)

const (
	maxTries = 8
	// maxBreaks is how many of them may go silent or break: each may have
	// cost a whole reply.
	maxBreaks = 3
	// maxWait is the longest wait a server may ask for. The user learns of
	// a longer one, instead of looking at a chat that hangs.
	maxWait = time.Minute
)

// Retry counts the failed tries of one request.
type Retry struct{ failed, broke, slept int }

// Next takes the error of a try and says how long to wait before the next
// one, or false if there should be none. Once it says no, it goes on to do so.
// slept says that the computer slept
// during the try, which is nobody's fault and doesn't count.
func (r *Retry) Next(err error, slept bool) (time.Duration, bool) {
	e, ok := errors.AsType[*Error](err)
	if !ok || e.NoRetry || e.RetryAfter > maxWait {
		return 0, false
	}
	switch e.Kind {
	case Broken, Unreachable:
		if slept && r.slept < maxTries { // a clock that runs wild has to end too
			r.slept++
			return pause(1), true
		}
	case RateLimit, Overloaded, ServerError:
	default:
		return 0, false
	}
	r.failed++
	if e.Kind == Broken {
		r.broke++
	}
	if r.failed >= maxTries || r.broke >= maxBreaks {
		return 0, false
	}
	if e.RetryAfter > 0 {
		return e.RetryAfter, true
	}
	return pause(r.failed), true
}

// pause is 1, 2, 4, 8, 16 and then 30 seconds, less up to a quarter by
// chance, so that not all who were sent away come back at once.
func pause(failed int) time.Duration {
	d := min(time.Second<<(failed-1), 30*time.Second)
	return d - rand.N(d/4) //nolint:gosec // nobody gains by guessing it
}
