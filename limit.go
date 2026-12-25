package deshi

import (
	"context"
	"encoding/json"
	"sync"
	"time"
)

// maxCall is how long a call may take in any case, as long as it is limited.
const maxCall = time.Hour

// limited is a server of which nobody can say whether it still works on a call.
// Those that the harness reaches for the user are such ones. The host's own have
// no limit, since a tool of theirs may wait for a person.
type limited interface {
	ToolServer
	// silence is how long a call may go without a sign of life.
	silence() time.Duration
	// callAlive is Call. The server calls alive for each sign of life.
	callAlive(ctx context.Context, tool string, arguments json.RawMessage, alive func()) (ToolResult, error)
}

// noAnswerError ends a call that was given up after so long.
type noAnswerError time.Duration

func (e noAnswerError) Error() string { return "no answer after " + span(time.Duration(e)) }

// callOf gives what calls a tool of the server. giveUp ends the call if it takes
// too long.
func (s *Session) callOf(server served, giveUp context.CancelCauseFunc) func(context.Context, string, json.RawMessage) (ToolResult, error) {
	l, ok := server.ToolServer.(limited)
	if !ok {
		return server.Call
	}
	return func(ctx context.Context, tool string, arguments json.RawMessage) (ToolResult, error) {
		return l.callAlive(ctx, tool, arguments, s.h.clock.watch(l.silence(), giveUp))
	}
}

// watch gives up a call when nothing was heard of it for so long, or when it
// takes too long at all. alive says that something was heard.
func (c clock) watch(silence time.Duration, giveUp context.CancelCauseFunc) (alive func()) {
	var mu sync.Mutex
	last, heard := time.Now(), false
	var check func()
	// One wait at a time, however often there is a sign.
	check = func() {
		mu.Lock()
		defer mu.Unlock()
		if !heard {
			giveUp(noAnswerError(silence))
			return
		}
		heard = false
		c.after(silence-time.Since(last), check)
	}
	c.after(silence, check)
	c.after(maxCall, func() { giveUp(noAnswerError(maxCall)) })
	return func() {
		mu.Lock()
		defer mu.Unlock()
		last, heard = time.Now(), true
	}
}
