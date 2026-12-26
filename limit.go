package deshi

import (
	"context"
	"sync"
	"time"
)

// maxCall is how long a call may take in any case, as long as it is limited.
const maxCall = time.Hour

// noAnswerError ends a call that was given up after so long.
type noAnswerError time.Duration

func (e noAnswerError) Error() string { return "no answer after " + span(time.Duration(e)) }

// watch gives a context for a call that somebody may give up on: it ends with
// a noAnswerError when nothing was heard for so long, or when the call takes too
// long at all. alive reports progress. Call stop when the call returns: it ends
// the timers and not the context, which may still be needed to read an answer to
// its end.
//
// That is for the servers that the harness reaches for the user: nobody can say
// whether one of those still works on a call. The host's own have no limit, since
// a tool of theirs may wait for a person.
func (c clock) watch(ctx context.Context, silence time.Duration) (within context.Context, alive, stop func()) {
	within, giveUp := context.WithCancelCause(ctx)
	var mu sync.Mutex
	last, heard, over := time.Now(), false, false
	// One wait at a time, however often there is a sign.
	var quiet timer
	mu.Lock()
	quiet = c.after(silence, func() {
		mu.Lock()
		defer mu.Unlock()
		if over || within.Err() != nil {
			return
		}
		if !heard {
			giveUp(noAnswerError(silence))
			return
		}
		heard = false
		quiet.Reset(silence - time.Since(last))
	})
	mu.Unlock()
	limit := c.after(maxCall, func() {
		mu.Lock()
		defer mu.Unlock()
		if !over {
			giveUp(noAnswerError(maxCall))
		}
	})
	clearTimers := func() {
		mu.Lock()
		defer mu.Unlock()
		over = true // a callback may already be waiting for the lock
		quiet.Stop()
		limit.Stop()
	}
	unregister := context.AfterFunc(within, clearTimers)
	stop = func() {
		unregister()
		clearTimers()
	}
	alive = func() {
		mu.Lock()
		defer mu.Unlock()
		last, heard = time.Now(), true
	}
	return within, alive, stop
}
