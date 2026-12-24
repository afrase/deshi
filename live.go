package deshi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"sync"
	"time"

	"github.com/afrase/deshi/internal/log"
)

// maxPassing is how many passing events wait for a reader. More are dropped.
const maxPassing = 1024

// live is what others see of a session while its goroutine works. Logged
// events are not kept here, only their number: a reader takes them from the
// file.
type live struct {
	mu      sync.Mutex
	n       int64 // the last record in the log
	closed  bool
	options Options
	running []Command
	readers map[*reader]bool

	// end is the end of the last turn while the log doesn't have it. Who
	// joins now would wait for it forever.
	end *passing
}

type reader struct {
	passing []passing
	wake    chan struct{} // holds a token when there may be more
}

// passing is an event without a number.
type passing struct {
	after int64 // the last record before it
	event Event
}

func (l *live) set(change func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	change()
	for r := range l.readers {
		select {
		case r.wake <- struct{}{}:
		default: // it has one
		}
	}
}

// pass gives an event to those who look now. It never waits for them.
func (l *live) pass(b Body) {
	e := Event{Time: time.Now().UTC().Truncate(time.Millisecond), Body: b} // as the log has it
	l.set(func() {
		_, last := b.(TurnEnded) // without it a reader would wait forever
		if last {
			l.end = &passing{l.n, e}
		}
		for r := range l.readers {
			if len(r.passing) < maxPassing || last {
				r.passing = append(r.passing, passing{l.n, e})
			}
		}
	})
}

func (l *live) join() (*reader, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil, ErrClosed
	}
	r := &reader{wake: make(chan struct{}, 1)}
	if l.end != nil {
		r.passing = append(r.passing, *l.end)
	}
	l.readers[r] = true
	return r, nil
}

func (l *live) leave(r *reader) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.readers, r)
}

// take gives what waits for r, and how far the log is.
func (l *live) take(r *reader) (waiting []passing, n int64, closed bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	waiting, r.passing = r.passing, nil
	return waiting, l.n, l.closed
}

// Events gives the log from event n on, parts that were rewound too, and goes
// on live with the passing events between them. It ends when the chat is
// closed, or with an error when ctx is done. A reader may be as slow as it
// likes: it misses passing events then, and no others.
func (s *Session) Events(ctx context.Context, n int64) iter.Seq2[Event, error] {
	return func(yield func(Event, error) bool) {
		if err := s.follow(ctx, n, func(e Event) bool { return yield(e, nil) }); err != nil {
			yield(Event{}, err)
		}
	}
}

// follow ends without an error when give says no.
func (s *Session) follow(ctx context.Context, from int64, give func(Event) bool) error {
	r, err := s.live.join()
	if err != nil {
		return err
	}
	defer s.live.leave(r)
	file, err := log.NewReader(s.dir)
	if err != nil {
		return err
	}
	defer file.Close() //nolint:errcheck // it was only read

	var at int64
	// logged gives what is new in the file, up to record n.
	logged := func(n int64) (bool, error) {
		for at < n {
			record, err := file.Next()
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			if err != nil {
				return false, err
			}
			at = record.N
			if e, ok := eventOf(record); ok && at >= from && !give(e) {
				return false, nil
			}
		}
		return true, nil
	}
	for {
		waiting, n, closed := s.live.take(r)
		for _, p := range waiting {
			if more, err := logged(p.after); !more {
				return err
			}
			if !give(p.event) {
				return nil
			}
		}
		if more, err := logged(n); !more || closed {
			return err
		}
		select {
		case <-r.wake:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// History gives the events of the chat as it stands, without what was
// rewound. To go on from there, ask Events for what comes after the highest
// number in it.
func (s *Session) History(ctx context.Context) iter.Seq2[Event, error] {
	return func(yield func(Event, error) bool) {
		events, err := s.stands(ctx)
		if err != nil {
			yield(Event{}, err)
			return
		}
		for _, e := range events {
			if !yield(e, nil) {
				return
			}
		}
	}
}

func (s *Session) stands(ctx context.Context) ([]Event, error) {
	s.live.mu.Lock()
	n := s.live.n
	s.live.mu.Unlock()
	records, err := s.recorded(ctx)
	if err != nil {
		return nil, err
	}
	return history(records[:min(n, int64(len(records)))]), nil
}

// recorded reads the log as it is now, also while somebody adds to it. It is
// for those who only read, outside of the session's goroutine.
func (s *Session) recorded(ctx context.Context) ([]log.Record, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.live.mu.Lock()
	closed := s.live.closed
	s.live.mu.Unlock()
	if closed {
		return nil, ErrClosed
	}
	l, records, err := log.Open(s.dir)
	if err != nil {
		return nil, err
	}
	if len(records) == 0 {
		return nil, errors.Join(fmt.Errorf("the chat can't be read: %w", l.ReadOnly()), l.Close())
	}
	return records, l.Close()
}
