package deshi

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// Session is an open chat. It may be used by many at a time.
//
// One goroutine owns all of it that isn't said to be fixed or to be live.
// Requests and commands have goroutines of their own, which hand it functions
// to run.
type Session struct {
	h     *Harness      // fixed, as are the next five
	id    string        // of the chat
	dir   string        // its folder
	first log.Session   // the first line of its log
	inbox chan func()   // what the goroutine is to do
	over  chan struct{} // closed when it does nothing any more
	live  live
	shut  sync.Once // guards the start of closing

	servers atomic.Pointer[[]served] // that the host gave, sorted by name; nil: none yet
	user    *userServers             // the user's own; fixed

	// The log is open, and its records are in memory, only while there is
	// something to do. A quiet chat holds neither.
	//
	// The lock is held as long as the log lacks something that only this
	// program knows: while a turn runs, a command is left running or a
	// record is owed. Whoever gets the lock takes all that is missing for the
	// work of a crash.
	lock     *log.Lock
	log      *log.Log
	records  []log.Record
	owed     []log.Body // records that could not be written yet
	turn     *turn      // nil in a quiet chat
	commands []*command // left running, or what they left behind
	offers   []offer    // of the servers, when somebody last spoke to the chat; nil: not since it was opened
	closing  bool
	quit     bool
}

func newSession(h *Harness, dir string, records []log.Record) *Session {
	s := &Session{h: h, id: filepath.Base(dir), dir: dir, inbox: make(chan func()), over: make(chan struct{})}
	s.user = &userServers{s: s, gone: map[string]<-chan struct{}{}}
	s.first, _ = records[0].Body.(log.Session) // it is always the first
	s.live.readers = map[*reader]bool{}
	s.live.n = int64(len(records))
	s.live.options = pickOf(records)
	return s
}

// lastOptions gives what was picked last, also in a part that was rewound.
func lastOptions(records []log.Record) (log.Options, bool) {
	for _, r := range slices.Backward(records) {
		if o, ok := r.Body.(log.Options); ok {
			return o, true
		}
	}
	return log.Options{}, false
}

func pickOf(records []log.Record) Options {
	o, _ := lastOptions(records)
	return Options{Connection: o.Connection, Model: o.Model, Effort: o.Effort}
}

// Info gives what a list shows of the chat.
func (s *Session) Info() Info {
	info, ok := log.ReadInfo(s.dir)
	if !ok { // the file is gone
		return Info{ID: s.id, Folder: s.first.Folder}
	}
	return Info(info)
}

// Options gives the picked model.
func (s *Session) Options() Options {
	_ = s.catchUp() // what was known before will do
	s.live.mu.Lock()
	defer s.live.mu.Unlock()
	return s.live.options
}

// SetOptions picks the model that is asked from the next message on. While a
// turn runs it is ErrRunning, and a *BusyError while another program works in
// the chat.
//
// If the server refuses the effort, the turn goes on without one, and an
// OptionsChanged says so.
func (s *Session) SetOptions(ctx context.Context, o Options) error {
	return s.ask(ctx, func() error {
		if s.turn != nil {
			return ErrRunning
		}
		if err := s.load(); err != nil {
			return err
		}
		defer s.unload()
		last, ok := lastOptions(s.records)
		_, picked, err := s.h.resolve(o, s.records)
		if err != nil {
			return err
		}
		if ok && reflect.DeepEqual(untold(last), picked) {
			return nil
		}
		return s.add(picked)
	})
}

// Send starts a turn. It returns once the message is in the log, or with an
// error if the chat did not take it: ErrRunning while a turn runs, a
// *BusyError while another program works in the chat.
func (s *Session) Send(ctx context.Context, p Prompt) error {
	return s.speak(ctx, func() error {
		if s.turn != nil {
			return ErrRunning
		}
		if err := s.load(); err != nil {
			return err
		}
		defer s.unload()
		in, err := p.input(s.dir)
		if err != nil {
			return err
		}
		return s.start(p.Cause, in)
	})
}

// Continue starts a turn without a new message, after one that failed, was
// stopped or was cut off. The model gets the chat as it is, and only if it
// had the last word a note that it should go on. If that turn was to make the
// chat shorter, it is begun again. The errors are those of Send.
func (s *Session) Continue(ctx context.Context) error {
	return s.speak(ctx, func() error {
		if s.turn != nil {
			return ErrRunning
		}
		if err := s.load(); err != nil {
			return err
		}
		defer s.unload()
		if hint, ok := cutShort(s.records); ok {
			return s.compactNow(hint, false)
		}
		answered, err := view.Answered(s.records)
		if err != nil {
			return err
		}
		var in log.Input
		if answered {
			in.Notes = []string{view.Note("continue", nil, continueText)}
		}
		return s.start("", in)
	})
}

// Close ends the turn that runs, every command of the chat and every server that
// was started for it, and returns
// when that is in the log. If ctx is done first it goes on by itself.
func (s *Session) Close(ctx context.Context) error {
	s.shut.Do(func() {
		s.work(s.close, func(error) { s.quit = true })
	})
	select {
	case <-s.over:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// close has a goroutine of its own.
func (s *Session) close() {
	var turnOver chan struct{}
	s.do(func() {
		s.closing = true
		if s.turn != nil {
			turnOver = s.turn.over
			s.halt(log.EndInterrupted, nil)
		}
	})
	if turnOver != nil {
		<-turnOver
	}
	var left []*command
	s.do(func() { left = slices.Clone(s.commands) })
	var stops sync.WaitGroup
	for _, c := range left {
		stops.Go(func() { s.protect(func() { s.stop(c) }) })
	}
	stops.Go(func() { s.protect(s.user.close) })
	stops.Wait()
	s.do(func() {
		s.quit = true
		if len(s.owed) > 0 { // the last chance
			if err := s.load(); err != nil {
				s.h.config.Log.Error("the end of a chat could not be written", "chat", s.id, "error", err)
			}
			s.unload()
		}
	})
}

// run is the session's goroutine.
func (s *Session) run() {
	defer func() {
		s.release()
		s.live.set(func() { s.live.closed = true })
		s.h.forget(s.id)
		close(s.over)
	}()
	for !s.quit {
		f := <-s.inbox
		if !s.protect(f) {
			s.failed()
		}
	}
}

// failed ends the turn after a panic in the session's goroutine. If even that
// panics, the turn is given up as it is.
func (s *Session) failed() {
	if s.protect(func() { s.halt(log.EndFailed, logged(errFault)) }) {
		return
	}
	s.protect(func() {
		if s.turn != nil {
			s.live.pass(TurnEnded{Turn: s.turn.number, How: log.EndFailed, Error: errorOf(logged(errFault))})
			s.drop()
			s.owed = nil // the next one to take the lock closes the books
			s.unload()
		}
	})
}

func (s *Session) protect(f func()) bool { return s.h.protect(s.id, f) }

// protect runs f and says whether it came to its end without a panic.
func (h *Harness) protect(chat string, f func()) (ok bool) {
	defer func() {
		p := recover()
		if p == nil {
			return
		}
		ok = false
		// The words of any other value may be made of a prompt or a key.
		what := fmt.Sprintf("a panic of the type %T", p)
		if e, isRuntime := p.(runtime.Error); isRuntime {
			what = e.Error()
		}
		defer func() { _ = recover() }() // the logger is the host's
		h.config.Log.Error("a fault in a chat", "chat", chat, "fault", what, "stack", string(debug.Stack()))
	}()
	f()
	return true
}

// work runs f in a goroutine of its own. If f panics, the session's goroutine
// runs broke.
func (s *Session) work(f func(), broke func(error)) {
	go func() {
		if !s.protect(f) {
			s.do(func() { broke(errFault) })
		}
	}()
}

// report is do for what a goroutine of the turn t has to say. If t is over
// by then, nobody wants to know.
func (s *Session) report(t *turn, f func()) {
	s.do(func() {
		if s.turn == t {
			f()
		}
	})
}

// do has f run by the session's goroutine and waits for it. If the session is
// over, f isn't run.
//
//nolint:contextcheck // what a chat has to be told outlives the call that began it
func (s *Session) do(f func()) { _ = s.hand(context.Background(), f) }

func (s *Session) hand(ctx context.Context, f func()) error {
	done := make(chan struct{})
	select {
	case s.inbox <- func() { defer close(done); f() }:
		<-done
		return nil
	case <-s.over:
		return ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ask is do for a call from outside. Once f has begun it isn't given up.
func (s *Session) ask(ctx context.Context, f func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	answer := errFault // if f panics
	if err := s.hand(ctx, func() {
		if s.closing {
			answer = ErrClosed
			return
		}
		answer = f()
	}); err != nil {
		return err
	}
	return answer
}

// load takes the lock of a quiet chat, opens its log and reads it, and then
// writes what is owed or what a crash left out. No turn starts before that
// works. With an error nothing stays open.
func (s *Session) load() error {
	taken := s.lock == nil
	if taken {
		lock, err := log.Acquire(s.dir, s.h.config.Program)
		if err != nil {
			return busy(err)
		}
		s.lock = lock
	}
	err := s.read()
	if err == nil {
		err = s.pay()
	}
	if err == nil && taken {
		err = s.closeBooks()
	}
	if err != nil {
		s.unload()
	}
	return err
}

func (s *Session) read() error {
	l, records, err := log.Open(s.dir)
	if err != nil {
		return err
	}
	if why := l.ReadOnly(); why != nil {
		return errors.Join(fmt.Errorf("the chat can only be read: %w", why), l.Close())
	}
	if err := l.Repair(); err != nil {
		return errors.Join(err, l.Close())
	}
	s.log, s.records = l, records
	s.live.set(func() {
		s.live.n, s.live.ours = int64(len(records)), true
		s.live.options = pickOf(records)
	})
	return nil
}

// unload lets go of the log, unless a turn needs it, and of the lock, unless
// something is still to come.
func (s *Session) unload() {
	if s.turn != nil {
		return
	}
	if s.log != nil {
		if err := s.log.Close(); err != nil {
			s.h.config.Log.Warn("a chat's log could not be closed", "chat", s.id, "error", err)
		}
		s.log, s.records = nil, nil
	}
	if len(s.commands) == 0 && len(s.owed) == 0 {
		s.release()
	}
}

// free gives a *BusyError if another program works in the chat.
func (s *Session) free() error {
	if s.lock != nil {
		return nil
	}
	return busy(log.Probe(s.dir))
}

func (s *Session) release() {
	if s.lock == nil {
		return
	}
	size, _ := s.logSize() // 0 only has the next one who looks read it all
	s.live.set(func() {
		if s.live.ours { // else the log could not be read, and what is in it still has to be counted
			s.live.ours, s.live.size = false, size
		}
	})
	if err := s.lock.Release(); err != nil {
		s.h.config.Log.Warn("a chat's lock could not be let go of", "chat", s.id, "error", err)
	}
	s.lock = nil
}

// add writes a record.
func (s *Session) add(b log.Body) error {
	r, err := s.log.Append(b)
	if err != nil {
		return err
	}
	s.records = append(s.records, r)
	s.live.set(func() {
		s.live.n = r.N
		switch b.(type) {
		case log.Options:
			s.live.options = pickOf(s.records)
		case log.End:
			s.live.end = nil
		}
	})
	return nil
}

// settle writes a record that the chat needs to go on: the result of a call,
// the end of a command or of a turn. If that fails, it is owed.
func (s *Session) settle(b log.Body) error {
	s.owed = append(s.owed, b)
	return s.pay()
}

func (s *Session) pay() error {
	for len(s.owed) > 0 {
		if err := s.add(s.owed[0]); err != nil {
			return err
		}
		s.owed = s.owed[1:]
	}
	return nil
}
