package engine

import (
	"context"
	"sync"
	"time"

	"github.com/afrase/deshi/internal/notes"
)

// timer is the part of time.Timer that a callback needs.
type timer interface {
	Stop() bool
	Reset(time.Duration) bool
}

// clock is what a chat needs of the time. Tests have one of their own, so
// that they wait for nothing.
type clock struct {
	// after calls f when d is over, in a goroutine of its own.
	after func(d time.Duration, f func()) timer
	// slept says whether the computer has slept since then.
	slept func(since time.Time) bool
}

var realClock = clock{
	after: func(d time.Duration, f func()) timer { return time.AfterFunc(d, f) },
	slept: func(since time.Time) bool {
		now := time.Now()
		return slept(now.Round(0).Sub(since.Round(0)), now.Sub(since))
	},
}

// wait returns when d is over, or with an error when ctx is done.
func (c clock) wait(ctx context.Context, d time.Duration) error {
	over := make(chan struct{})
	t := c.after(d, func() { close(over) })
	defer t.Stop()
	select {
	case <-over:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// slept compares how far two clocks went: the one on the wall and the one
// that stands still while the computer sleeps. Somebody may set the first
// one, but seldom by much.
func slept(wall, awake time.Duration) bool { return wall-awake > 10*time.Second }

// maxCall is how long a call may take in any case, as long as it is limited.
const maxCall = time.Hour

// noAnswerError ends a call that was given up after so long.
type noAnswerError time.Duration

func (e noAnswerError) Error() string { return "no answer after " + notes.Span(time.Duration(e)) }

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
