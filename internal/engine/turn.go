package engine

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/attempt"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/notes"
	"github.com/afrase/deshi/internal/shell"
	"github.com/afrase/deshi/internal/view"
)

// turn is a turn that runs. The first three don't change in it.
type turn struct {
	number int
	conn   Connection
	over   chan struct{} // closed at its end
	retry  timer         // until the next try, if any
	cancel func()        // ends a request that is under way
	plan   attempt.State

	busy    bool       // a request or a command is under way and will report; if not, the turn waits for its next try
	request int64      // the record of the request that is under way; 0 before it is sent
	bytes   int64      // its size
	tokens  int64      // the same, estimated
	began   time.Time  // when that was sent
	tries   api.Retry  // that failed since the last reply
	empty   bool       // the last reply was empty
	cuts    int        // how many replies in a row were cut inside a call
	calls   []log.Call // of the last reply, those without a result
	command *command   // the one that runs in front
	prune   []string   // nil: not asked; empty: applied; else calls to prune after success
	asks    bool       // or the call in front is a question to the user
	steers  []*steer   // the messages that wait for the next step
	end     *log.End   // set when the turn is to end as soon as it isn't busy

	summary     *summary    // set while the model is asked for one
	trial       *log.Shrink // what the request leaves out; logged if the server takes it
	full        bool        // the server has said that the chat is too big
	wakes       bool        // a command ended while the user's compaction ran, and that is worth a turn
	compactions int         // that the harness began by itself
	halvings    int         // that were tried

	handOver func() // sends the command in front to the background, or takes a question back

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
	n := s.news(false, share(options.Window))
	files, given := givenFiles(s.records)
	if moved := n.Told != nil && n.Told.Folder != ""; !given || moved {
		in.Files = s.instructions(share(options.Window))
		if given && sameTexts(in.Files, files) { // another copy of the project, most of the time
			in.Files = nil
		}
	}
	in.Notes, in.Told = slices.Concat(n.Notes, in.Notes), n.Told
	if err := s.begin(log.Turn{Cause: cause}, conn, options); err != nil {
		return err
	}
	if len(in.Notes)+len(in.Images) > 0 || in.Text != "" {
		if err := s.add(in); err != nil {
			s.halt(log.EndFailed, notWritten(err))
			return err
		}
	}
	s.send()
	return nil
}

// begin writes the start of a turn, to which it gives a number.
func (s *Session) begin(b log.Turn, conn Connection, options log.Options) error {
	b.Turn, b.Program = 1, s.h.config.Program
	for _, r := range s.records {
		if t, ok := r.Body.(log.Turn); ok {
			b.Turn = t.Turn + 1
		}
	}
	if err := s.add(b); err != nil {
		return err
	}
	s.turn = &turn{number: b.Turn, conn: conn, plan: attempt.New(options), over: make(chan struct{})}
	s.turn.plan.Longer(conn, attempt.LastReply(s.records))
	return nil
}

// replied takes in what came of a request.
func (s *Session) replied(reply log.Reply, err error) {
	t := s.turn
	t.busy = false
	s.h.price(reply.Usage, t.conn, t.plan.Options)
	reply.Request = t.request
	reply.By = log.By{t.plan.Options.API, t.plan.Options.URL, t.plan.Options.Model}
	switch {
	case t.request == 0: // nothing was sent
		s.halt(log.EndFailed, logged(err))
		return
	case err != nil && t.end != nil:
		s.cut(reply)
		return
	case err != nil:
		s.handleRequestFailure(reply, err)
		return
	}
	t.tries = api.Retry{}
	if t.summary != nil {
		s.summed(reply)
		return
	}
	t.full = reply.Stop == log.StopWindow
	if err := s.keepTrial(); err != nil {
		s.halt(log.EndFailed, notWritten(err))
		return
	}
	asked := s.log.Calls()
	for i, c := range reply.Calls {
		c.Call = fmt.Sprintf("c%d", asked+i+1)
		reply.Calls[i] = meant(c)
	}
	if err := s.add(reply); err != nil {
		s.halt(log.EndFailed, notWritten(err))
		return
	}
	t.calls = reply.Calls
	s.goOn(reply)
}

// cut keeps what came of a request that was called off, and ends the turn. If
// that can't be written, nor can the end, which says so.
func (s *Session) cut(reply log.Reply) {
	if s.turn.summary != nil { // half a summary is none
		_ = s.add(log.Void{Request: reply.Request, Usage: reply.Usage, Error: log.Error{
			Kind: string(KindInterrupted), Message: "the turn ended before the summary did",
		}})
	} else {
		if reply.Text != "" { // so the server took it
			_ = s.keepTrial()
		}
		reply.Cut = true
		_ = s.add(reply)
	}
	s.finish()
}

// goOn does what comes after a reply.
func (s *Session) goOn(reply log.Reply) {
	t := s.turn
	end, over := endOf(reply)
	wasEmpty := t.empty
	t.empty = over && end.How == log.EndDone && strings.TrimSpace(reply.Text) == ""
	tooLong := reply.Stop == log.StopLength || reply.Stop == log.StopWindow
	if !tooLong {
		t.cuts = 0
	}
	t.plan.Longer(t.conn, reply)
	switch {
	case t.end != nil:
		s.finish()
	case len(t.steers) > 0 && over && end.How != log.EndRefused:
		s.send()
	case t.empty && !wasEmpty:
		// Now and then a model says nothing after a command's result. Asked
		// the same again it says nothing again. Twice means it has no more
		// to add.
		s.prod(view.Note("continue", nil, continueText))
	case over:
		s.halt(end.How, end.Error)
	case tooLong:
		s.wasCut(reply.Half)
	default:
		s.next()
	}
}

const (
	continueText = "Go on from where you stopped."
	cutText      = "Your reply was cut at its length limit, inside a tool call. That call was not run."
	maxCuts      = 2 // in a row, after which the turn ends
)

// wasCut tells the model that its reply was cut inside a call. half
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

// handleRequestFailure voids a try that got no reply. If there is to be
// another one, the turn waits for it. That one is built from the log again, so it has the same
// bytes, and no command can have run meanwhile. What the server refused is only
// sent again if something can be taken out of it, and so is what no number of
// tries got through.
func (s *Session) handleRequestFailure(reply log.Reply, err error) {
	t := s.turn
	failure := logged(err)
	t.plan.Answered(reply)
	easier := s.remedy(failure)
	wait, again := time.Duration(0), true
	if easier != nil {
		t.tries = api.Retry{}
	} else {
		wait, again = t.tries.Next(err, s.h.clock.slept(t.began))
		// The tries are used up, so a smaller request gets only one.
		if !again && t.plan.AfterRetries(s.records, t.trial, failure, t.bytes) {
			easier, again = s.send, true
		}
	}
	void := log.Void{Request: t.request, Error: *failure, Usage: reply.Usage}
	if again {
		void.Again = time.Now().Add(wait).UTC().Truncate(time.Millisecond)
	}
	if err := s.add(void); err != nil {
		failure, again = notWritten(err), false
	}
	switch {
	case !again:
		s.halt(log.EndFailed, t.plan.Unanswered(t.conn, failure))
	case easier != nil:
		easier()
	default:
		t.retry = s.h.clock.after(wait, func() { s.report(t, s.send) })
	}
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
		return log.End{How: log.EndFailed, Error: full}, len(r.Calls) == 0 && !r.Half
	case r.Stop == log.StopLength:
		return log.End{How: log.EndLength}, len(r.Calls) == 0 && !r.Half
	default:
		return log.End{How: log.EndDone}, len(r.Calls) == 0
	}
}

// next runs the next call of the reply. After the last one it sends the
// results.
func (s *Session) next() {
	t := s.turn
	for len(t.calls) > 0 && t.end == nil {
		c := t.calls[0]
		why := useless(c, s.first.Offered())
		switch {
		case why != "":
			s.answer(log.Result{Call: c.Call, How: log.HowNotRun, Text: why})
			continue
		case c.Tool == mcp || c.Tool == log.ViewImage:
			s.runTool(c)
		default:
			s.launch(c)
		}
		return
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
	if err := s.finishPruning(t); err != nil {
		t.end.How, t.end.Error = log.EndFailed, notWritten(err)
	}
	if err := s.settle(*t.end); err != nil {
		t.unwritten = notWritten(err)
		s.live.pass(TurnEnded{Turn: t.number, How: log.EndFailed, Error: errorOf(t.unwritten)})
	}
	s.drop()
	s.wake(t.wakes)
	s.unload()
}

// drop forgets the turn, whatever its state.
func (s *Session) drop() {
	t := s.turn
	if t == nil {
		return
	}
	s.turn = nil
	if t.retry != nil {
		t.retry.Stop()
	}
	for _, m := range t.steers {
		m.stopWait()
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
// model. told says that a summary just did, but the model wasn't asked to go
// on. The log has to be loaded.
func (s *Session) wake(told bool) {
	if s.turn != nil || s.closing || len(s.owed) > 0 || !mayWake(s.records) {
		return
	}
	if !told && !notes.Due(s.records, false).Wakes {
		return
	}
	if err := s.start(causeEnded, log.Input{}); err != nil {
		s.h.config.Log.Warn("a chat could not go on after a command ended", "chat", s.id, "error", err)
	}
}
