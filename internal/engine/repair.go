package engine

import (
	"path/filepath"
	"slices"
	"sync"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/shell"
	"github.com/afrase/deshi/internal/view"
)

// books are what a program that crashed left open in a log.
type books struct {
	tools   []log.Tool    // of the chat
	started []log.Command // whose end nobody saw
	open    []log.Call    // without a result, all of one reply
	reply   log.Reply     // the one they are of, or the last of the turn
	asked   string        // the last tool call without a process
	behind  bool          // a command before them went to the background
	asks    bool          // a call before them was a question to the user
	crashed bool          // one before them has got its result after the crash
	last    bool          // nothing was asked of the model after reply
	request int64         // the try that got no answer; 0 for none
	turn    int           // that has no end; 0 for none
}

// openBooks reads them off the log. What a fork was copied from belongs to
// another chat, and nothing is closed for that one.
func openBooks(records []log.Record) *books {
	b := &books{}
	if len(records) == 0 {
		return b
	}
	var copied int64
	if s, ok := records[0].Body.(log.Session); ok {
		b.tools = s.Offered()
		if s.From != nil {
			copied = s.From.At
		}
	}
	for _, r := range records[min(copied, int64(len(records))):] {
		b.read(r)
	}
	return b
}

func (b *books) read(r log.Record) {
	switch body := r.Body.(type) {
	case log.Turn:
		b.turn, b.last = body.Turn, false
	case log.End, log.Rewind: // a rewind is only made between turns
		b.turn = 0
	case log.Input:
		b.last = false
	case log.Request:
		b.request, b.last = r.N, false
	case log.Void:
		b.request = 0
	case log.Compact:
		b.request = 0
		if body.By == log.CompactByUser { // that was all the turn was for
			b.reply, b.last = log.Reply{Stop: log.StopEnd}, true
		}
	case log.Reply:
		b.request, b.reply, b.last = 0, body, true
		b.open, b.behind, b.asks, b.crashed = body.Calls, false, false, false
	case log.Command:
		if body.Tool != "" || body.Server != "" { // it has no process to look for
			b.asked = body.Call
			break
		}
		b.started = append(b.started, body)
	case log.Result:
		if len(b.open) > 0 {
			b.open = b.open[1:]
		}
		b.behind = b.behind || body.How == log.HowRunning
		b.asks = b.asks || body.Asks
		// What became of a call to a server may be unknown without a crash too,
		// and those after it run then.
		cutOff := body.How == log.HowUnknown && (body.Call != b.asked || body.Text == shell.CutOff)
		b.crashed = b.crashed || cutOff || body.Text == notRun(log.EndInterrupted)
		if body.How != log.HowRunning && !body.Left {
			b.over(body.Call)
		}
	case log.Ended:
		if !body.Left {
			b.over(body.Call)
		}
	default:
	}
}

func (b *books) over(call string) {
	b.started = slices.DeleteFunc(b.started, func(c log.Command) bool { return c.Call == call })
}

func (b *books) closed() bool {
	return len(b.started)+len(b.open) == 0 && b.request == 0 && b.turn == 0
}

// end says how the turn ended. If the reply was the last word, only the
// record of the end is missing.
func (b *books) end() log.End {
	end, over := endOf(b.reply)
	if !b.last || !over {
		end = log.End{How: log.EndInterrupted}
	}
	end.Turn = b.turn
	return end
}

// closeBooks writes what a program that crashed could not write any more, and
// stops what it left running. The caller has just taken the chat's lock, so
// that program is gone. No command is ever run again.
//
// All of it is read off the log, so that a crash in here is no matter.
func (s *Session) closeBooks() error {
	b := openBooks(s.records)
	if b.closed() {
		return nil
	}
	stuck := s.h.stopLeftovers(s.dir, b.started)
	bodies := s.results(b, stuck)
	if b.request != 0 {
		bodies = append(bodies, log.Void{
			Request: b.request, Error: log.Error{Kind: string(KindInterrupted), Message: "the program ended before the reply did"},
		})
	}
	for i, c := range b.started {
		if len(b.open) > 0 && c.Call == b.firstRun() { // its result says it
			continue
		}
		e := log.Ended{Call: c.Call, How: log.HowUnknown}
		if len(stuck[i]) > 0 {
			e.Reason = stuckError(stuck[i]).Error()
		}
		bodies = append(bodies, e)
	}
	if b.turn != 0 {
		bodies = append(bodies, b.end())
	}
	for _, body := range bodies {
		if err := s.add(body); err != nil {
			return err
		}
	}
	return nil
}

// firstRun is the call that was running, or about to.
func (b *books) firstRun() string {
	for _, c := range b.open {
		if useless(c, b.tools) == "" {
			return c.Call
		}
	}
	return ""
}

// results gives each open call the result it can still get. stuck are the
// processes of each started command that could not be ended.
func (s *Session) results(b *books, stuck [][]int) []log.Body {
	end, over := endOf(b.reply)
	_, picked, _ := view.Picked(s.records)
	var results []log.Body
	for _, c := range b.open {
		r := log.Result{Call: c.Call, How: log.HowNotRun}
		i := slices.IndexFunc(b.started, func(started log.Command) bool { return started.Call == c.Call })
		switch {
		case b.reply.Stop == log.StopLength || b.reply.Stop == log.StopWindow:
			r.Text = shell.NotRunCut
		case over: // it was refused
			r.Text = notRun(end.How)
		case useless(c, b.tools) != "":
			r.Text = useless(c, b.tools)
		case b.behind:
			r.Text = shell.NotRunBehind
		case b.asks:
			r.Text = notRunAsked
		case b.crashed || c.Call != b.firstRun():
			r.Text = notRun(log.EndInterrupted)
		case i < 0 && c.Call != b.asked: // the record comes before a command or tool begins
			r.Text = notRun(log.EndInterrupted)
		default:
			r.How, r.Text = log.HowUnknown, shell.CutOff
			if i < 0 {
				break
			}
			if err := stuckError(stuck[i]); err != nil {
				r.Text += "\n[" + err.Error() + "]"
			}
			if file := b.started[i].Out; file != "" {
				r.Text, r.Written = shell.Text(filepath.Join(s.dir, file), view.Shown(file), r.Text, share(picked.Window))
			}
		}
		results = append(results, r)
	}
	return results
}

// stopLeftovers stops commands of a program that is gone, all at once, and
// gives for each the processes that could not be ended. The caller holds the
// lock of the chat in dir.
func (h *Harness) stopLeftovers(dir string, commands []log.Command) [][]int {
	stuck := make([][]int, len(commands))
	var stops sync.WaitGroup
	for i, c := range commands {
		stops.Go(func() {
			h.protect(filepath.Base(dir), func() {
				var err error
				// Every command of the chat has the mark, and none of them
				// belongs to a program that lives.
				if stuck[i], err = shell.StopLeftover(c.PID, c.Start, "DESHI_CHAT="+dir); err != nil {
					h.config.Log.Warn("a command that a crash left running could not be looked for", "chat", filepath.Base(dir), "call", c.Call, "error", err)
				}
				if len(stuck[i]) > 0 {
					h.config.Log.Warn("a command that a crash left running could not be ended", "chat", filepath.Base(dir), "call", c.Call, "processes", stuck[i])
				}
			})
		})
	}
	stops.Wait()
	return stuck
}
