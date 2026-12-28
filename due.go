package deshi

import (
	"cmp"
	"fmt"
	"slices"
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

// known is what the path has told the model, as far as it can become wrong.
type known struct {
	running map[string]bool       // commands that run
	folder  string                // where commands run
	leftOut bool                  // commands or calls ran in a part that is gone, and nobody has said so
	servers map[string]log.Server // the tool servers
	display map[string]string     // level of detail of each skill description
	skills  map[string]string     // the hashes of the skills
	rules   bool                  // the model knows what skills are for
	forgot  bool                  // it has forgotten what it read of them, and no note has said so
	named   []string              // skills that the user has named with /name, the last one last
}

// knownOn reads it off the log. The model has the folder from the system
// text, which names the one that the first chat of a line of forks began in.
func knownOn(records []log.Record) known {
	s, _ := records[0].Body.(log.Session)
	k := known{
		running: map[string]bool{}, folder: firstFolder(s), leftOut: s.From != nil && s.From.Commands,
		servers: map[string]log.Server{}, display: map[string]string{}, skills: map[string]string{},
	}
	for _, r := range view.Path(records) {
		switch b := r.Body.(type) {
		case log.Result:
			if b.How == log.HowRunning {
				k.running[b.Call] = true
			}
		case log.Input:
			k.hear(b.Told)
			if b.Skill != nil {
				k.named = slices.DeleteFunc(k.named, func(name string) bool { return name == b.Skill.Name })
				k.named = append(k.named, b.Skill.Name)
			}
		case log.Compact:
			clear(k.running)
			clear(k.servers)
			clear(k.skills)
			clear(k.display)
			k.rules, k.forgot = false, true
			k.folder = firstFolder(s)
			k.hear(b.Told)
		case log.Rewind:
			k.leftOut = k.leftOut || slices.ContainsFunc(records[b.To:r.N-1], isCommand)
		default:
		}
	}
	return k
}

func firstFolder(s log.Session) string {
	if s.First != nil {
		return s.First.Folder
	}
	return s.Folder
}

func isCommand(r log.Record) bool {
	_, ok := r.Body.(log.Command)
	return ok
}

// hear takes in what a message told the model.
func (k *known) hear(told *log.Told) {
	if told == nil {
		return
	}
	for _, call := range told.Running {
		k.running[call] = true
	}
	for _, call := range slices.Concat(told.Ended, told.Elsewhere) {
		delete(k.running, call)
	}
	k.folder = cmp.Or(told.Folder, k.folder)
	k.leftOut = k.leftOut && !told.LeftOut
	for name, server := range told.Servers {
		if server == nil {
			delete(k.servers, name)
		} else {
			k.servers[name] = *server
		}
	}
	for name, state := range told.Skills {
		if state == "" {
			delete(k.skills, name)
			delete(k.display, name)
		} else {
			k.skills[name], k.rules = state, true
			if k.display != nil {
				k.display[name] = told.SkillDisplay[name]
			}
		}
	}
	k.forgot = k.forgot && told.Skills == nil
}

// due compares what the path has told the model with what is so now. Nothing
// is kept beside the log, so what was told only in a part that is gone from
// the path is told again.
//
// With anew it is for a model that is about to forget all but the system
// text: that one is also told what stays as it was.
func due(records []log.Record, anew bool) news {
	k := knownOn(records)
	s, _ := records[0].Body.(log.Session)
	var copied int64
	if s.From != nil {
		copied = s.From.At
	}
	var n news
	var told log.Told
	var running []string // now, or in a fork when it was made; the oldest first
	started := map[string]log.Record{}
	command := func(call string) log.Command {
		c, _ := started[call].Body.(log.Command)
		return c
	}
	for _, r := range records {
		switch b := r.Body.(type) {
		case log.Command:
			started[b.Call] = r
		case log.Result:
			if b.How == log.HowRunning {
				running = append(running, b.Call)
			}
		case log.Ended: // a second one is that of what it left behind
			running = slices.DeleteFunc(running, func(call string) bool { return call == b.Call })
			if !k.running[b.Call] {
				continue
			}
			delete(k.running, b.Call)
			told.Ended = append(told.Ended, b.Call)
			n.notes = append(n.notes, endedNote(command(b.Call), b))
			// Who stopped a command knows that it ended.
			n.wakes = n.wakes || b.How != log.HowStopped || b.Reason != ""
		default:
		}
	}
	for _, call := range running {
		c := command(call)
		switch foreign := started[call].N <= copied; {
		case foreign && k.running[call]:
			told.Elsewhere = append(told.Elsewhere, call)
			n.notes = append(n.notes, view.Note("in another chat", [][2]string{{"call", call}}, fmt.Sprintf(
				"%s, process %d, was started in the chat this one was copied from. "+
					"You get no note when it ends. Leave it alone unless the user asks.", brief(c.Command), c.PID)))
		case !foreign && (anew || !k.running[call]):
			told.Running = append(told.Running, call)
			n.notes = append(n.notes, view.Note("still running", nil, fmt.Sprintf(
				"%s: %s, process %d, output %q", call, brief(c.Command), c.PID, view.Shown(c.Out))))
		}
	}
	if k.leftOut {
		told.LeftOut = true
		n.notes = append(n.notes, view.Note("left out", nil, leftOutText))
	}
	if anew {
		k.folder = firstFolder(s)
	}
	if s.Folder != k.folder {
		told.Folder = s.Folder
		n.notes = append(n.notes, view.Note("folder", nil,
			fmt.Sprintf("Your commands now run in %s, no longer in %s.", s.Folder, k.folder)))
	}
	if len(n.notes) > 0 {
		n.told = &told
	}
	return n
}

const leftOutText = "Part of this chat is left out from here. Commands or tool calls ran in it, and what they changed is still changed. " +
	"Look again before you rely on a file you read."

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
