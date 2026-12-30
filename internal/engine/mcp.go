package engine

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/notes"
	"github.com/afrase/deshi/internal/shell"
	"github.com/afrase/deshi/internal/view"
)

// mcp is the one tool for all tools of servers. Those come and go, but the list
// of tools in a request can't change without making earlier reasoning invalid.
// So the model learns of them in notes, and from this tool itself.
const mcp = log.MCP

// errand is a tool ready to run. Only the native image reader has no server.
type errand struct {
	server    served
	tool      Tool
	arguments json.RawMessage
}

// finding is what a call gets for which no server's tool is called: what it
// looked up, or why it can't be done. last says how it went. asks says that the
// tool is a question to the user.
type finding struct {
	how, text, last string
	asks            bool
}

func notCalled(format string, args ...any) finding {
	return finding{how: log.HowNotRun, last: "[not run: " + fmt.Sprintf(format, args...) + "]"}
}

// runTool runs a non-shell call in its own goroutine. A local read uses the
// same start record, cancellation and result handling as a server call.
//
//nolint:contextcheck // a call outlives the one that began the turn
func (s *Session) runTool(call log.Call) {
	t := s.turn
	ctx, cancel := context.WithCancelCause(context.Background())
	// It can't go on in the background, so a message waits for it.
	t.busy, t.command, t.cancel, t.handOver = true, nil, func() { cancel(nil) }, func() {}
	s.work(func() {
		defer cancel(nil)
		obs := new(connectionTime)
		measured := context.WithValue(ctx, connectionKey{}, obs)
		var found finding
		var ms int64
		e := &errand{tool: Tool{Name: call.Tool}, arguments: call.Input}
		if call.Tool == mcp {
			beganLookup := time.Now()
			e, found = s.lookUp(measured, call.Input)
			ms = time.Since(beganLookup).Milliseconds()
		}
		if ctx.Err() != nil {
			s.report(t, s.calledOff)
			return
		}
		if e == nil {
			r := log.Result{Call: call.Call, How: found.how, Bytes: int64(len(found.text))}
			r.Out = s.keepText(&r, found.text, len(found.text), "", found.last, share(t.plan.Options.Window))
			s.report(t, func() {
				obs.record(&r, ms)
				t.asks = found.asks
				s.ran(nil, r)
			})
			return
		}
		began := false
		s.report(t, func() { began = s.asked(call, e, cancel) })
		if !began {
			return
		}
		r := s.carryOut(measured, t, call.Call, e)
		obs.record(&r, ms)
		s.report(t, func() { s.ran(nil, r) })
	}, func(err error) {
		if s.turn == t {
			s.broke(err)
		}
	})
}

// lookUp reads what a call wants. The errand is nil if there is nothing to ask a
// server for.
//
// Without arguments a tool is explained and never called: a model that leaves
// them out gets what it needs, and nothing has happened.
func (s *Session) lookUp(ctx context.Context, input json.RawMessage) (*errand, finding) {
	var asked struct {
		Server, Tool string
		Arguments    json.RawMessage
	}
	if err := json.Unmarshal(input, &asked); err != nil {
		return nil, notCalled("`server` and `tool` have to be names")
	}
	s.look(ctx)
	servers := s.serving()
	i := slices.IndexFunc(servers, func(server served) bool { return server.name == asked.Server })
	if i < 0 {
		names := make([]string, len(servers))
		for i, server := range servers {
			names[i] = notes.OneLine(server.name)
		}
		return nil, notCalled("there is no server %q. There are: %s", notes.Brief(asked.Server), cmp.Or(strings.Join(names, ", "), "none"))
	}
	server := servers[i]
	has, err := s.ready(ctx, server, asked.Tool)
	if err != nil {
		return nil, notCalled("%s", wordsOf(err))
	}
	if asked.Tool == "" {
		return nil, finding{how: log.HowEnded, text: has.list(), last: "[give `tool` without `arguments` for the full description and schema]"}
	}
	if i = has.find(asked.Tool); i < 0 {
		return nil, notCalled("%s has no tool %q. It has: %s", notes.OneLine(has.name), notes.Brief(asked.Tool), has.names(maxNames))
	}
	tool := has.tools[i]
	explained := tool.explained(has.name)
	arguments, given := notes.Arguments(asked.Arguments)
	var why string
	switch lacks := notes.Missing(tool.Schema, arguments); {
	case !given:
		return nil, explained
	case arguments == nil:
		why = "`arguments` is not a JSON object"
	case len(lacks) == 1:
		why = fmt.Sprintf("%q is missing", lacks[0])
	case len(lacks) > 1:
		why = fmt.Sprintf("these are missing: %q", lacks)
	default:
		return &errand{server: server, tool: tool, arguments: arguments}, finding{}
	}
	explained.how, explained.last = log.HowNotRun, notCalled("%s", why).last
	return nil, explained
}

// ready gives the tools of a server before one of them is used. One of the
// user's is started for that: what was kept of it may be old.
func (s *Session) ready(ctx context.Context, server served, tool string) (offer, error) {
	if u, ok := server.ToolServer.(*userServer); ok {
		return away(ctx, s, func() (offer, error) { return u.reach(ctx, tool) })
	}
	o, err := s.offerOf(ctx, server)
	if err != nil {
		err = fmt.Errorf("%s gave no list of its tools: %w", server.name, err)
	}
	return o, err
}

// asked records the call before the tool runs. It says no if that is needed no
// more: the turn has ended meanwhile, or the user has said something already.
func (s *Session) asked(call log.Call, e *errand, cancel context.CancelCauseFunc) bool {
	t := s.turn
	t.asks = e.tool.Asks
	if t.asks && t.end == nil && slices.ContainsFunc(t.steers, func(m *steer) bool { return m.user }) {
		s.ran(nil, log.Result{Call: call.Call, How: log.HowNotRun, Text: "[not run: the user has sent a message]"})
		return false
	}
	if t.asks {
		t.handOver = func() { cancel(errTakenBack) }
	}
	if t.end == nil {
		if u, ok := e.server.ToolServer.(*userServer); ok {
			u.knows(slices.ContainsFunc(view.Path(s.records), func(r log.Record) bool {
				c, ok := r.Body.(log.Command)
				return ok && c.Server == e.server.name
			}))
		}
		err := s.add(log.Command{
			Call: call.Call, Server: e.server.name, Tool: e.tool.Name, Out: outputFile(call.Call),
			Start: time.Now().UTC().Truncate(time.Millisecond),
		})
		if err == nil {
			return true
		}
		s.halt(log.EndFailed, notWritten(err))
	}
	s.calledOff()
	return false
}

// invoke keeps a built-in tool on the session that requested it. A late
// callback after a Stop must not change this turn or a later one.
func (s *Session) invoke(ctx context.Context, t *turn, e *errand) (ToolResult, error) {
	if !e.tool.prune {
		return e.server.Call(ctx, e.tool.Name, e.arguments)
	}
	var result ToolResult
	err := s.ask(ctx, func() error {
		if s.turn != t || t.end != nil {
			return errNotBegun
		}
		var err error
		result, err = s.prune(e.arguments)
		return err
	})
	return result, err
}

// carryOut calls the tool. It is never called twice, so what came of a call that
// broke off nobody can say.
func (s *Session) carryOut(ctx context.Context, t *turn, call string, e *errand) log.Result {
	began := time.Now()
	type answer struct {
		ToolResult

		shots []shot
	}
	localImage := e.server.ToolServer == nil && e.tool.Name == log.ViewImage
	came, err := away(ctx, s, func() (answer, error) {
		if localImage {
			image, err := s.viewImage(e.arguments)
			if err != nil {
				return answer{ToolResult: ToolResult{Failed: true, Text: wordsOf(err)}}, nil
			}
			return answer{shots: []shot{image}}, nil
		}
		result, err := s.invoke(ctx, t, e)
		if err != nil {
			return answer{}, err
		}
		return answer{result, s.sized(result.Images, result.uris)}, nil
	})
	took := time.Since(began)
	text := came.Text
	if came.help != "" {
		text = above(text, came.help)
	}
	r := log.Result{Call: call, How: log.HowEnded, Took: took.Milliseconds(), Failed: came.Failed, Bytes: int64(len(text))}
	pictures := s.develop(came.shots, &r)
	if localImage && err == nil && len(r.Images) == 0 {
		r.Failed = true
	}
	last := fmt.Sprintf("[done in %.1f s", took.Seconds())
	if r.Failed {
		last = fmt.Sprintf("[the tool reported an error, %.1f s", took.Seconds())
	}
	if came.lost != "" {
		last += ". " + came.lost
	}
	last += "]"
	late, isLate := errors.AsType[noAnswerError](err)
	undone, isUndone := errors.AsType[notRunError](err)
	switch {
	case err == nil:
	case ctx.Err() == nil && isUndone:
		r.How, last = log.HowNotRun, notCalled("%s", wordsOf(undone)).last
	case ctx.Err() == nil && isLate:
		r.How, last = log.HowStopped, fmt.Sprintf("[%s. %s]", late.Error(), maybeDone)
	case ctx.Err() == nil:
		r.How = log.HowUnknown
		last = fmt.Sprintf("[broke off after %.1f s: %s. %s]", took.Seconds(), wordsOf(err), maybeDone)
	case errors.Is(context.Cause(ctx), errTakenBack):
		r.How, last = log.HowStopped, "[taken back: "+errTakenBack.Error()+"]"
	case errors.Is(err, errNotBegun):
		r.How = log.HowNotRun
		s.report(t, func() { last = notRun(t.end.How) })
	default:
		r.How = log.HowStopped
		s.report(t, func() { last = stoppedCall(took, t.end) })
	}
	s.keepText(&r, text, len(came.Text), pictures, last, share(t.plan.Options.Window))
	return r
}

// errTakenBack is why a question ends without an answer.
var errTakenBack = errors.New("the user sent a message instead")

const (
	// It holds too for a question that was never put, as its arguments were wrong.
	notRunAsked = "[not run: the call before it is a question to the user]"
	maybeDone   = "It may or may not have been done"
)

// stoppedCall is what the model reads of a call that was going on when its turn
// was halted.
func stoppedCall(took time.Duration, end *log.End) string {
	by := " by the user"
	why := whyStopped(shell.Result{How: shell.Stopped}, end)
	if why != "" {
		by, why = "", ": "+why
	}
	return fmt.Sprintf("[stopped%s after %.1f s%s. %s]", by, took.Seconds(), why, maybeDone)
}

func outputFile(call string) string { return filepath.Join("out", call+".txt") }

// keepText writes all of a text, and under it the lines on its pictures, to the
// call's output file. The result gets what the model does: at most so many bytes,
// with the line that says how it went as the last one. If there is nothing to
// write there is no file. Only the first own bytes of the text are the tool's.
func (s *Session) keepText(r *log.Result, text string, own int, pictures, last string, limit int) (file string) {
	r.Text = last
	whole := text
	switch {
	case strings.TrimSpace(text) == "":
		text, whole = "", pictures
	case pictures != "":
		whole = above(text, pictures)
	}
	if whole == "" {
		return ""
	}
	file, r.Written = outputFile(r.Call), [][2]int{}
	if err := writeNew(filepath.Join(s.dir, file), whole); err != nil {
		s.h.config.Log.Warn("the output of a call could not be kept", "chat", s.id, "call", r.Call, "error", err)
		r.Text = strings.TrimSuffix(last, "]") + ". " + shell.NotAllKept + "]"
	}
	// The lines on the pictures stay beside a long text.
	if pictures != "" {
		part := shell.Cut(pictures, view.Shown(file), limit/2)
		r.Clipped = part != pictures
		r.Text = above(part, r.Text)
	}
	if text != "" {
		if strings.TrimSpace(text[:own]) == "" {
			own = 0
		}
		part, written := shell.Parts(text, view.Shown(file), own, limit-len(r.Text)-1)
		r.Clipped = r.Clipped || part != text
		r.Text, r.Written = above(part, r.Text), written // and a newline
	}
	return file
}

func above(text, below string) string { return strings.TrimSuffix(text, "\n") + "\n" + below }

// writeNew never opens an old file: another chat may share that one.
func writeNew(path, text string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) //nolint:gosec // a path of ours
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	return errors.Join(err, f.Close())
}

// wordsOf is what an error of a server says, in one line that isn't too long.
func wordsOf(err error) string {
	return strings.TrimSuffix(notes.Start(notes.OneLine(err.Error()), 500), ".")
}
