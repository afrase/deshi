package deshi

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/afrase/deshi/internal/catalog"
)

const (
	// catalogWait is how long a Refresh is held up for the public list at most. That
	// goes for all of them that wait for the same request.
	catalogWait = 3 * time.Second
	// catalogTime is how long the list may take to come at all.
	catalogTime = 30 * time.Second
	// catalogPause is how long nobody tries again after it has failed. Else a network
	// that blocks it would hold up every Refresh.
	catalogPause = 10 * time.Minute
)

// fetching is the one request for the public list that may run at a time.
type fetching struct {
	mu     sync.Mutex
	done   chan struct{} // closed when it is over; nil: none runs
	late   chan struct{} // closed when nobody should wait for it any longer
	cancel context.CancelFunc
	err    error     // of the last one that is over
	failed time.Time // when that was
	closed bool      // there are no more
}

// publicList is the copy of the public list; nil if there is none or it isn't to be
// used.
func (h *Harness) publicList() *catalog.List {
	if !h.usesCatalog() {
		return nil
	}
	return h.catalog.List()
}

func (h *Harness) usesCatalog() bool { return h.config.UseCatalog == nil || h.config.UseCatalog() }

// fetchCatalog fetches the public list if it is time to, and gives a function that
// waits for it, but not if there is an old copy to go on with. The list is for all
// connections, so the request goes on also if the caller gives up or has waited long
// enough: whoever looks later has it then.
//
//nolint:contextcheck // the request has a time limit of its own
func (h *Harness) fetchCatalog(ctx context.Context) (settle func()) {
	done, late := h.startFetch()
	if done == nil || h.publicList() != nil {
		return func() {}
	}
	return func() {
		select {
		case <-done:
		case <-late:
		case <-ctx.Done():
		}
	}
}

// startFetch gives what is closed when the request is over, and when it takes long.
// Both are nil if there is no need for one.
func (h *Harness) startFetch() (done, late <-chan struct{}) {
	if !h.usesCatalog() {
		return nil, nil
	}
	f := &h.fetching
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.done != nil {
		return f.done, f.late
	}
	if f.closed || f.err != nil && time.Since(f.failed) < catalogPause || !h.catalog.Old() {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), catalogTime)
	over, long := make(chan struct{}), make(chan struct{})
	f.done, f.late, f.cancel = over, long, cancel
	timer := h.clock.after(catalogWait, func() { close(long) })
	go func() {
		defer close(over)
		defer timer.Stop()
		err := errors.New("it broke")
		defer func() { f.over(err) }()
		h.protect("", func() {
			if err = h.catalog.Fetch(ctx); err != nil {
				h.config.Log.Warn("the public list of models could not be fetched", "error", err)
			}
		})
	}()
	return over, long
}

func (f *fetching) over(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancel()
	f.done, f.err, f.failed = nil, err, time.Now()
}

// RefreshCatalog fetches the public list if its copy is over a day old, as a Refresh
// does, and waits for it. It asks no server for its models, so a program can call it
// in the background as it starts, for connections that have been there for long.
//
//nolint:contextcheck // the request has a time limit of its own
func (h *Harness) RefreshCatalog(ctx context.Context) error {
	if done, _ := h.startFetch(); done == nil && !h.usesCatalog() {
		return nil
	}
	return h.WaitForCatalog(ctx)
}

// WaitForCatalog waits until the public list has come, if a Refresh has asked for it,
// and says why it couldn't be fetched the last time. It is for a program that ends
// after a Refresh, since Close gives up a request that still runs. Any other has the
// list with the next Models.
func (h *Harness) WaitForCatalog(ctx context.Context) error {
	f := &h.fetching
	f.mu.Lock()
	done := f.done
	f.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.err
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
