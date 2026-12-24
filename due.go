package deshi

import (
	"fmt"
	"strings"
	"time"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// news is what the model has to be told with its next message.
type news struct {
	notes []string
	told  *log.Told // the same for the log; nil if there is nothing
	wakes bool      // it is worth a turn of its own
}

// due compares what the path has told the model with what is so now. Nothing
// is kept beside the log, so what was told only in a part that is gone from
// the path is told again.
func due(records []log.Record) news {
	running := map[string]bool{} // the commands that run, as far as the model knows
	for _, r := range view.Path(records) {
		switch b := r.Body.(type) {
		case log.Result:
			if b.How == log.HowRunning {
				running[b.Call] = true
			}
		case log.Input:
			hear(running, b.Told)
		case log.Compact:
			clear(running)
			hear(running, b.Told)
		default:
		}
	}
	var n news
	commands := map[string]log.Command{}
	for _, r := range records {
		switch b := r.Body.(type) {
		case log.Command:
			commands[b.Call] = b
		case log.Ended:
			if !running[b.Call] {
				continue
			}
			delete(running, b.Call) // a second end is that of what it left behind
			if n.told == nil {
				n.told = &log.Told{}
			}
			n.told.Ended = append(n.told.Ended, b.Call)
			n.notes = append(n.notes, endedNote(commands[b.Call], b))
			// Who stopped a command knows that it ended.
			n.wakes = n.wakes || b.How != log.HowStopped || b.Reason != ""
		default:
		}
	}
	return n
}

// hear takes in what a message told the model.
func hear(running map[string]bool, told *log.Told) {
	if told == nil {
		return
	}
	for _, call := range told.Running {
		running[call] = true
	}
	for _, call := range told.Ended {
		delete(running, call)
	}
}

func endedNote(c log.Command, e log.Ended) string {
	how, after, reason := "ended", " after "+span(ms(e.Took)), ""
	if e.Reason != "" {
		reason = ": " + e.Reason
	}
	switch {
	case e.How == log.HowUnknown: // nobody saw when
		how, after = "cut off when the program that ran it ended", ""
	case e.Reason != "":
		how = "stopped"
	case e.How == log.HowStopped:
		how = "stopped by the user"
	case e.Exit != nil:
		how = fmt.Sprintf("exit %d", *e.Exit)
	}
	left := ""
	if e.Left {
		left = " It left processes running."
	}
	return view.Note("command ended", [][2]string{{"call", e.Call}}, fmt.Sprintf(`%s, process %d: %s%s%s.%s Output: %q`,
		brief(c.Command), c.PID, how, after, reason, left, view.Shown(c.Out)))
}

// brief is the start of a command, in one line.
func brief(command string) string {
	const most = 100
	runes := []rune(strings.Join(strings.Fields(command), " "))
	if len(runes) <= most {
		return string(runes)
	}
	return string(runes[:most]) + "..."
}

// span writes 2 h 1 min.
func span(d time.Duration) string {
	switch minutes := int(d.Minutes()); {
	case minutes < 1:
		return fmt.Sprintf("%.0f s", d.Seconds())
	case minutes < 60:
		return fmt.Sprintf("%d min", minutes)
	default:
		return fmt.Sprintf("%d h %d min", minutes/60, minutes%60)
	}
}

// causeEnded is the cause of a turn that the harness starts itself.
const causeEnded = "command ended"

// maxOwnTurns is how many of those may follow each other without the user, so
// that a server that crashes again and again can't spend money all night.
const maxOwnTurns = 20

// mayWake says whether the harness may start a turn: the last one ended as
// done, nothing was rewound since, and it didn't start too many in a row.
//
// A turn that only made the chat shorter doesn't count: after a Stop the chat
// is as quiet as before.
func mayWake(records []log.Record) bool {
	done, own := false, 0
	compacting := false
	for _, r := range view.Path(records) {
		switch b := r.Body.(type) {
		case log.Turn:
			compacting = b.Cause == causeCompact
			done = done && compacting
			switch b.Cause {
			case "":
				own = 0
			case causeEnded:
				own++
			}
		case log.Input:
			if b.Steered && b.Text != "" {
				own = 0
			}
		case log.Rewind:
			done = false
		case log.End:
			done = b.How == log.EndDone && (done || !compacting)
		default:
		}
	}
	return done && own < maxOwnTurns
}
