package deshi

import (
	"context"
	"sync"
	"time"
)

const (
	// catalogWait is how long a Refresh is held up for the public list at most.
	catalogWait = 3 * time.Second
	// catalogTime is how long the list may take to come at all.
	catalogTime = 30 * time.Second
)

// fetching is the one request for the public list that may run at a time.
type fetching struct {
	mu     sync.Mutex
	done   chan struct{} // closed when it is over; nil: none runs
	cancel context.CancelFunc
	closed bool // there are no more
}

// fetchCatalog fetches the public list if it is time to, and gives a function that
// waits for it. The list is for all connections, so the request goes on also if the
// caller gives up or has waited long enough: whoever looks later has it then.
//
//nolint:contextcheck // the request has a time limit of its own
func (h *Harness) fetchCatalog(ctx context.Context) (settle func()) {
	done := h.startFetch()
	if done == nil {
		return func() {}
	}
	late := make(chan struct{})
	h.clock.after(catalogWait, func() { close(late) })
	return func() {
		select {
		case <-done:
		case <-late:
		case <-ctx.Done():
		}
	}
}

// startFetch gives what is closed when the request is over, or nil if there is no
// need for one.
func (h *Harness) startFetch() <-chan struct{} {
	f := &h.fetching
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.done != nil {
		return f.done
	}
	if f.closed || !h.catalog.Old() {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), catalogTime)
	done := make(chan struct{})
	f.done, f.cancel = done, cancel
	go func() {
		defer close(done)
		defer f.over()
		h.protect("", func() {
			if err := h.catalog.Fetch(ctx); err != nil {
				h.config.Log.Warn("the public list of models could not be fetched", "error", err)
			}
		})
	}()
	return done
}

func (f *fetching) over() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancel()
	f.done = nil
}

// stop ends the request that runs and lets no other begin.
func (f *fetching) stop(ctx context.Context) {
	f.mu.Lock()
	f.closed = true
	done := f.done
	if done != nil {
		f.cancel()
	}
	f.mu.Unlock()
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-ctx.Done():
	}
}
