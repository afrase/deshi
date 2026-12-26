package deshi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"os"
	"path/filepath"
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
	n       int64 // the last record in the log, as far as this program knows
	ours    bool  // nobody else can write to the log, so that is n for sure
	size    int64 // of the file when somebody last looked if another program has added to it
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

// last gives the number of the last record.
func (l *live) last() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.n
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

// catchUp counts what another program has added to the log since this one last
// wrote to it.
func (s *Session) catchUp() error {
	s.live.mu.Lock()
	ours, size := s.live.ours, s.live.size
	s.live.mu.Unlock()
	if ours {
		return nil
	}
	now, err := s.logSize()
	if err != nil || now == size {
		return err
	}
	records, err := s.readAll()
	if err != nil {
		return err
	}
	s.live.set(func() {
		// What this program writes meanwhile it counts itself, once that is done: a
		// write that fails is taken back.
		if n := int64(len(records)); !s.live.ours && n >= s.live.n {
			s.live.n, s.live.size, s.live.options = n, now, pickOf(records)
		}
	})
	return nil
}

func (s *Session) logSize() (int64, error) {
	file, err := os.Stat(filepath.Join(s.dir, "log.jsonl"))
	if err != nil {
		return 0, err
	}
	return file.Size(), nil
}

// Events gives the log from event n on, parts that were rewound too, and goes
// on live with the passing events between them. It ends when the chat is
// closed, or with an error when ctx is done. A reader may be as slow as it
// likes: it misses passing events then, and no others.
//
// What another program adds from now on comes when this one looks at the log
// again, as it does for History and before a turn.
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
	_ = s.catchUp()    // if the chat was closed just now, what was known before will do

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
// rewound, also what another program has added so far. To go on from there, ask
// Events for what comes after the highest number in it.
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
	if err := s.catchUp(); err != nil {
		return nil, err
	}
	n := s.live.last()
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
	return s.readAll()
}

func (s *Session) readAll() ([]log.Record, error) {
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
