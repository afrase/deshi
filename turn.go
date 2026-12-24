package deshi

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/instructions"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/shell"
	"github.com/afrase/deshi/internal/view"
)

// turn is a turn that runs. The first four don't change in it.
type turn struct {
	number  int
	conn    Connection
	options log.Options
	over    chan struct{} // closed at its end
	cancel  func()        // ends a request that is under way

	busy    bool       // a request or a command is under way and will report; if not, the turn waits for its next try
	request int64      // the record of the request that is under way; 0 before it is sent
	began   time.Time  // when that was sent
	tries   api.Retry  // that failed since the last reply
	empty   bool       // the last reply was empty
	cuts    int        // how many replies in a row were cut inside a command
	calls   []log.Call // of the last reply, those without a result
	command *command   // the one that runs in front
	steers  []*steer   // the messages that wait for the next step
	end     *log.End   // set when the turn is to end as soon as it isn't busy

	handOver func() // sends the command in front to the background

	// These may be read when over and killed are closed.
	unwritten *log.Error    // why the end is not in the log
	killed    chan struct{} // closed when the command in front was stopped; nil if none was
	stuck     []int         // its processes that could not be ended
}

// start begins a turn with a message, or with none if in is empty and there
// is nothing to tell the model. The log has to be loaded. With an error no
// turn runs.
func (s *Session) start(cause string, in log.Input) error {
	conn, options, err := s.model()
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(view.Path(s.records), hasInstructions) {
		in.Files = s.instructions(options.Window)
	}
	n := due(s.records)
	in.Notes, in.Told = slices.Concat(n.notes, in.Notes), n.told

	number := 1
	for _, r := range s.records {
		if t, ok := r.Body.(log.Turn); ok {
			number = t.Turn + 1
		}
	}
	if err := s.add(log.Turn{Turn: number, Cause: cause, Program: s.h.config.Program}); err != nil {
		return err
	}
	s.turn = &turn{number: number, conn: conn, options: options, over: make(chan struct{})}
	if len(in.Notes)+len(in.Images) > 0 || in.Text != "" {
		if err := s.add(in); err != nil {
			s.halt(log.EndFailed, notWritten(err))
			return err
		}
	}
	s.send()
	return nil
}

// model gives the connection and the options for a new turn. What was known
// of the model when it was picked stands, unless the connection has another
// address since.
func (s *Session) model() (Connection, log.Options, error) {
	picked, _ := lastOptions(s.records)
	conn, now, err := s.h.resolve(pickOf(s.records))
	if err != nil || now.API == picked.API && now.URL == picked.URL {
		return conn, picked, err
	}
	return conn, now, s.add(now)
}

// hasInstructions says whether a record gave the model the instruction files,
// or was the place to do it.
func hasInstructions(r log.Record) bool {
	switch r.Body.(type) {
	case log.Input, log.Compact:
		return true
	default:
		return false
	}
}

func (s *Session) instructions(window int64) []log.File {
	found, err := instructions.Read(s.first.Folder, share(window))
	if err != nil {
		s.h.config.Log.Warn("not all instruction files were read", "chat", s.id, "error", err)
	}
	files := make([]log.File, len(found))
	for i, f := range found {
		files[i] = log.File(f)
	}
	return files
}

// send asks the model to go on with the chat as it is in the log.
//
//nolint:contextcheck // a request outlives the call that began the turn
func (s *Session) send() {
	t := s.turn
	if !s.take() {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.busy, t.request, t.cancel = true, 0, cancel
	records := s.records // more may be added behind them, no more
	s.work(func() {
		defer cancel()
		reply, err := s.exchange(ctx, t, records)
		s.report(t, func() { s.replied(reply, err) })
	}, func(err error) {
		if s.turn == t {
			s.replied(log.Reply{}, err)
		}
	})
}

// exchange builds a request, logs it, sends it and reads the reply. It has a
// goroutine of its own, since the key store, the server and the host's
// environment may all take their time.
func (s *Session) exchange(ctx context.Context, t *turn, records []log.Record) (log.Reply, error) {
	adapter, err := s.h.adapter(ctx, t.conn, s.h.config.Env(s.id))
	if err != nil {
		return log.Reply{}, err
	}
	chat, err := view.Build(records)
	if err != nil {
		return log.Reply{}, fmt.Errorf("the chat makes no request: %w", err)
	}
	body, err := adapter.Build(api.Request{
		Chat: chat, Model: t.options.Model, Effort: t.options.Effort,
		Output: t.options.Output, Adaptive: t.options.Adaptive,
		Image: func(i log.Image) ([]byte, error) { return os.ReadFile(filepath.Join(s.dir, i.File)) },
	})
	if err != nil {
		return log.Reply{}, err
	}
	var n int64
	s.do(func() {
		if err = ctx.Err(); err != nil {
			return
		}
		if err = s.add(log.Request{Bytes: int64(len(body)), For: log.ForTurn}); err != nil {
			s.halt(log.EndFailed, notWritten(err))
			return
		}
		n = s.records[len(s.records)-1].N
		t.request, t.began = n, time.Now()
	})
	if err != nil {
		return log.Reply{}, err
	}
	return adapter.Stream(ctx, body, func(d api.Delta) {
		if d.Thinking != "" {
			s.live.pass(Thinking{Request: n, Text: d.Thinking})
		}
		if d.Text != "" {
			s.live.pass(Text{Request: n, Text: d.Text})
		}
	})
}

// replied takes in what came of a request.
func (s *Session) replied(reply log.Reply, err error) {
	t := s.turn
	t.busy = false
	reply.Request = t.request
	reply.By = log.By{t.options.API, t.options.URL, t.options.Model}
	switch {
	case t.request == 0: // nothing was sent
		s.halt(log.EndFailed, logged(err))
		return
	case err != nil && t.end != nil: // it was called off
		reply.Cut = true
		_ = s.add(reply) // if it can't be written, nor can the end, which says so
		s.finish()
		return
	case err != nil:
		s.lost(reply.Usage, err)
		return
	}
	t.tries = api.Retry{}
	asked := s.log.Calls()
	for i := range reply.Calls {
		reply.Calls[i].Call = fmt.Sprintf("c%d", asked+i+1)
	}
	if err := s.add(reply); err != nil {
		s.halt(log.EndFailed, notWritten(err))
		return
	}
	t.calls = reply.Calls
	s.goOn(reply)
}

// goOn does what comes after a reply.
func (s *Session) goOn(reply log.Reply) {
	t := s.turn
	end, over := endOf(reply)
	wasEmpty := t.empty
	t.empty = over && end.How == log.EndDone && strings.TrimSpace(reply.Text) == ""
	if reply.Stop != log.StopLength {
		t.cuts = 0
	}
	switch {
	case t.end != nil:
		s.finish()
	case len(t.steers) > 0 && over && (end.How == log.EndDone || end.How == log.EndLength):
		s.send()
	case t.empty && !wasEmpty:
		// Now and then a model says nothing after a command's result. Asked
		// the same again it says nothing again. Twice means it has no more
		// to add.
		s.prod(view.Note("continue", nil, continueText))
	case over:
		s.halt(end.How, end.Error)
	case reply.Stop == log.StopLength:
		s.wasCut(reply.Half)
	default:
		s.next()
	}
}

const (
	continueText = "Go on from where you stopped."
	cutText      = "Your reply was cut at its length limit, inside a command. That command was not run."
	maxCuts      = 2 // in a row, after which the turn ends
)

// wasCut tells the model that its reply was cut inside a command. half
// says that this one can only be told in a note.
func (s *Session) wasCut(half bool) {
	t := s.turn
	t.cuts++
	if t.cuts > maxCuts {
		s.halt(log.EndLength, nil)
		return
	}
	for len(t.calls) > 0 {
		s.answer(log.Result{Call: t.calls[0].Call, How: log.HowNotRun, Text: shell.NotRunCut})
	}
	if half && t.end == nil {
		s.prod(view.Note("cut", nil, cutText))
		return
	}
	s.next()
}

// prod asks the model to go on with a note.
func (s *Session) prod(note string) {
	if err := s.add(log.Input{Steered: true, Notes: []string{note}}); err != nil {
		s.halt(log.EndFailed, notWritten(err))
		return
	}
	s.send()
}

// lost voids a try that got no reply. If there is to be another one, the
// turn waits for it. That one is built from the log again, so it has the same
// bytes, and no command can have run meanwhile.
func (s *Session) lost(usage *log.Usage, err error) {
	t := s.turn
	failure := logged(err)
	wait, again := t.tries.Next(err, s.h.clock.slept(t.began))
	void := log.Void{Request: t.request, Error: *failure, Usage: usage}
	if again {
		void.Again = time.Now().Add(wait).UTC().Truncate(time.Millisecond)
	}
	if err := s.add(void); err != nil {
		failure, again = notWritten(err), false
	}
	if !again {
		s.halt(log.EndFailed, failure)
		return
	}
	s.h.clock.after(wait, func() { s.report(t, s.send) })
}

// endOf gives the end of a turn that has r as its last reply, or false if
// the turn goes on after it.
func endOf(r log.Reply) (log.End, bool) {
	switch {
	case r.Cut:
		return log.End{}, false
	case r.Stop == log.StopRefusal:
		return log.End{How: log.EndRefused}, true
	case r.Stop == log.StopWindow:
		full := &log.Error{Kind: string(KindTooBig), Message: "the chat has filled the model's window"}
		return log.End{How: log.EndFailed, Error: full}, true
	case r.Stop == log.StopLength:
		return log.End{How: log.EndLength}, len(r.Calls) == 0 && !r.Half
	default:
		return log.End{How: log.EndDone}, len(r.Calls) == 0
	}
}

// next runs the next command of the reply. After the last one it sends the
// results.
func (s *Session) next() {
	t := s.turn
	for len(t.calls) > 0 && t.end == nil {
		c := t.calls[0]
		if c.Bad == "" {
			s.launch(c)
			return
		}
		s.answer(log.Result{Call: c.Call, How: log.HowNotRun, Text: shell.NotRunArguments(c.Bad)})
	}
	if t.end != nil {
		s.finish()
		return
	}
	s.send()
}

// answer logs the result of the first call that has none. If that can't be
// written the turn has to end.
func (s *Session) answer(r log.Result) {
	s.turn.calls = s.turn.calls[1:]
	if err := s.settle(r); err != nil && s.turn.end == nil {
		s.turn.end = &log.End{Turn: s.turn.number, How: log.EndFailed, Error: notWritten(err)}
	}
}

// halt ends the turn, at once or as soon as what is under way has reported.
// The first reason counts.
func (s *Session) halt(how string, err *log.Error) {
	t := s.turn
	if t == nil {
		return
	}
	if t.end == nil {
		t.end = &log.End{Turn: t.number, How: how, Error: err}
	}
	switch {
	case !t.busy:
		s.finish()
	case t.command != nil:
		s.kill()
	default:
		t.cancel()
	}
}

// finish closes the books of a turn that isn't busy.
func (s *Session) finish() {
	t := s.turn
	for len(t.calls) > 0 {
		s.answer(log.Result{Call: t.calls[0].Call, How: log.HowNotRun, Text: notRun(t.end.How)})
	}
	if err := s.settle(*t.end); err != nil {
		t.unwritten = notWritten(err)
		s.live.pass(TurnEnded{Turn: t.number, How: log.EndFailed, Error: errorOf(t.unwritten)})
	}
	s.drop()
	s.wake()
	s.unload()
}

// drop forgets the turn, whatever its state.
func (s *Session) drop() {
	t := s.turn
	if t == nil {
		return
	}
	s.turn = nil
	for _, m := range t.steers {
		m.taken <- false
	}
	close(t.over)
}

// notRun is what a call gets when the turn ended before its command began.
func notRun(end string) string {
	switch end {
	case log.EndStopped:
		return shell.NotRunStopped
	case log.EndLength:
		return shell.NotRunCut
	case log.EndRefused:
		return "[not run: the model refused to go on]"
	case log.EndInterrupted:
		return "[not run: the program was closed]"
	default:
		return "[not run: the turn failed]"
	}
}

// wake starts a turn if a command has ended and nobody else will tell the
// model. The log has to be loaded.
func (s *Session) wake() {
	if s.turn != nil || s.closing || len(s.owed) > 0 || !due(s.records).wakes || !mayWake(s.records) {
		return
	}
	if err := s.start(causeEnded, log.Input{}); err != nil {
		s.h.config.Log.Warn("a chat could not go on after a command ended", "chat", s.id, "error", err)
	}
}
