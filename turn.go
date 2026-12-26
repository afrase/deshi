package deshi

import (
	"cmp"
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

// turn is a turn that runs. The first three don't change in it.
type turn struct {
	number int
	conn   Connection
	over   chan struct{} // closed at its end
	retry  timer         // until the next try, if any
	cancel func()        // ends a request that is under way
	attempt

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
	if moved := n.told != nil && n.told.Folder != ""; !given || moved {
		in.Files = s.instructions(share(options.Window))
		if given && sameTexts(in.Files, files) { // another copy of the project, most of the time
			in.Files = nil
		}
	}
	in.Notes, in.Told = slices.Concat(n.notes, in.Notes), n.told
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
	s.turn = &turn{number: b.Turn, conn: conn, attempt: newAttempt(options), over: make(chan struct{})}
	s.turn.longer(conn, lastReply(s.records))
	return nil
}

// model gives the connection and the options for a new turn. What was known
// of the model when it was picked stands, unless the connection has another
// address since, or somebody names another API and no reply came yet. A size of
// which nobody knew anything then is taken in.
func (s *Session) model() (Connection, log.Options, error) {
	conn, options, moved, err := s.h.modelOf(s.records)
	if moved {
		err = s.add(options)
	}
	return conn, options, err
}

// modelOf is model for any log. moved says that the options are not in it.
func (h *Harness) modelOf(records []log.Record) (conn Connection, options log.Options, moved bool, err error) {
	picked, _ := lastOptions(records)
	conn, now, err := h.resolve(pickOf(records), records)
	switch {
	case err != nil:
		return conn, picked, false, err
	case now.API != picked.API || now.URL != picked.URL:
		return conn, now, true, nil
	case picked.Window == 0 && now.Window > 0:
		picked = untold(picked)
		picked.Window, picked.Output = now.Window, cmp.Or(picked.Output, now.Output)
		return conn, picked, true, nil
	default:
		return conn, picked, false, nil
	}
}

// givenFiles gives the instruction files that the model has, and whether it has
// had any message at all. The first one brings them, and so does a compaction.
func givenFiles(records []log.Record) (files []log.File, given bool) {
	for _, r := range view.Path(records) {
		switch b := r.Body.(type) {
		case log.Input:
			if len(b.Files) > 0 {
				files = b.Files
			}
			given = true
		case log.Compact:
			files, given = b.Files, true
		default:
		}
	}
	return files, given
}

func sameTexts(a, b []log.File) bool {
	return slices.EqualFunc(a, b, func(a, b log.File) bool { return a.Text == b.Text })
}

func (s *Session) instructions(limit int) []log.File {
	found, err := instructions.Read(s.first.Folder, limit)
	if err != nil {
		s.h.config.Log.Warn("not all instruction files were read", "chat", s.id, "error", err)
	}
	files := make([]log.File, len(found))
	for i, f := range found {
		files[i] = log.File(f)
	}
	return files
}

// send asks the model to go on with the chat as it is in the log, or for a
// summary if the chat is about to become too long.
//
//nolint:contextcheck // a request outlives the call that began the turn
func (s *Session) send() {
	t := s.turn
	if !s.take() {
		return
	}
	if t.summary == nil && t.trial == nil &&
		(t.full || isFull(view.Tokens(s.records), t.options.Window)) && s.mayCompact(s.records, false) {
		t.compactions++
		t.summary = &summary{by: log.CompactByHarness}
	}
	why, noCalls := log.ForTurn, false
	more := t.leftOut(t.trial)
	if t.summary != nil {
		why, noCalls = log.ForCompact, t.summary.noCalls
		more = append(more, log.Input{Notes: []string{view.Note("compact", nil, joined(" ", compactText, t.summary.hint))}})
	}
	request, tokens, err := s.request(s.records, t.conn, t.options, noCalls, more...)
	if err != nil {
		s.halt(log.EndFailed, logged(err))
		return
	}
	t.tokens = tokens

	ctx, cancel := context.WithCancel(context.Background())
	t.busy, t.request, t.cancel = true, 0, cancel
	over := t.options.API
	s.work(func() {
		defer cancel()
		reply, err := s.exchange(ctx, t, over, request, why)
		s.report(t, func() { s.replied(reply, err) })
	}, func(err error) {
		if s.turn == t {
			s.replied(log.Reply{}, err)
		}
	})
}

// request makes the next request of a chat, as if more were in its log too,
// and estimates its size in tokens.
func (s *Session) request(records []log.Record, c Connection, o log.Options, noCalls bool, more ...log.Body) (api.Request, int64, error) {
	records = with(records, more...)
	chat, err := view.Build(records)
	if err != nil {
		return api.Request{}, 0, fmt.Errorf("the chat makes no request: %w", err)
	}
	return api.Request{
		Chat: chat, Model: o.Model, Effort: o.Effort, Adaptive: o.Adaptive, NoCalls: noCalls, Without: o.Without,
		Window: o.Window, Output: cmp.Or(o.Asked, o.Output), Typed: c.Limits[o.Model].Output > 0,
		Image: func(i log.Image) ([]byte, error) { return os.ReadFile(filepath.Join(s.dir, i.File)) },
	}, view.Tokens(records), nil
}

// with gives the records with more at their end that is not in the log.
func with(records []log.Record, more ...log.Body) []log.Record {
	records = slices.Clip(records)
	for _, b := range more {
		records = append(records, log.Record{N: int64(len(records)) + 1, Body: b})
	}
	return records
}

// exchange builds a request, logs it, sends it and reads the reply. It has a
// goroutine of its own, since the key store, the server and the host's
// environment may all take their time.
func (s *Session) exchange(ctx context.Context, t *turn, over string, request api.Request, why string) (log.Reply, error) {
	adapter, err := s.h.adapter(ctx, t.conn, over, s.id)
	if err != nil {
		return log.Reply{}, err
	}
	body, err := adapter.Build(request)
	if err != nil {
		return log.Reply{}, err
	}
	var n int64
	s.do(func() {
		if err = ctx.Err(); err != nil {
			return
		}
		if err = s.add(log.Request{Bytes: int64(len(body)), For: why}); err != nil {
			s.halt(log.EndFailed, notWritten(err))
			return
		}
		n = s.records[len(s.records)-1].N
		t.request, t.bytes, t.began = n, int64(len(body)), time.Now()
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
	case err != nil && t.end != nil:
		s.cut(reply)
		return
	case err != nil:
		s.lost(reply, err)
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
	t.longer(t.conn, reply)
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

// lost voids a try that got no reply. If there is to be another one, the
// turn waits for it. That one is built from the log again, so it has the same
// bytes, and no command can have run meanwhile. What the server refused is only
// sent again if something can be taken out of it, and so is what no number of
// tries got through.
func (s *Session) lost(reply log.Reply, err error) {
	t := s.turn
	failure := logged(err)
	t.answered(reply)
	easier := s.remedy(failure)
	wait, again := time.Duration(0), true
	if easier != nil {
		t.tries = api.Retry{}
	} else {
		wait, again = t.tries.Next(err, s.h.clock.slept(t.began))
		// The tries are used up, so a smaller request gets only one.
		if !again && !t.nowhere && mayBeAField(failure) && t.simpler(s.records, t.trial, failure, t.bytes) {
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
		s.halt(log.EndFailed, s.h.unanswered(t.conn, &t.attempt, failure))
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
		case c.Tool == mcp:
			s.consult(c)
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
	if !told && !due(s.records, false).wakes {
		return
	}
	if err := s.start(causeEnded, log.Input{}); err != nil {
		s.h.config.Log.Warn("a chat could not go on after a command ended", "chat", s.id, "error", err)
	}
}
