package deshi

import (
	"context"
	"time"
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
