package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/afrase/deshi"
)

// kind says how a block looks.
type kind int

const (
	kindUser kind = iota
	kindReply
	kindThinking
	kindTool
	kindRemark // what happened, in the words of this program
	kindFailure
)

// block is one thing on the screen. It is made of typed events alone: the text
// that the model gets has a form of its own, which may change.
type block struct {
	kind    kind
	text    string // of a kind that opens it is the first line
	detail  string // what there is to open; "" for nothing. A tool has its own.
	request int64  // whose reply this is a part of, 0 for none
	live    bool   // more of it is coming in
	tool    *tool
	open    bool

	drawn drawing
}

// opens says whether there is more to see than what a closed block shows.
func (b *block) opens() bool { return b.tool != nil || b.detail != "" }

// tool is a call of the model: a command, or a tool of a server.
type tool struct {
	call    string
	name    string // "" for a shell command
	command string
	how     string // howWaiting, howStarted or the word of the event
	exit    *int
	took    time.Duration
	started time.Time
	failed  bool
	left    bool // it ended, but processes that it started live on
	job     bool // it went on in the background
	result  *deshi.CommandResult
	output  tail // what came in while it was looked at
}

// The states before there is a result, beside the words of deshi's events.
const (
	howWaiting = "waiting"
	howStarted = "started"
	howRunning = "running" // deshi's word for in the background
	howEnded   = "ended"
	howDone    = "done"
	howStopped = "stopped"
)

// busy says whether something of it runs outside of a turn.
func (t *tool) busy() bool { return t.how == howRunning || t.left }

// transcript is a chat as the screen has it.
type transcript struct {
	blocks []*block
	tools  map[string]*block
	seen   int64 // the highest event number so far
	copied int64 // up to here a fork was copied, 0 for no fork

	folder  string
	options deshi.OptionsChanged
	running bool // a turn runs
	since   time.Time
	summing bool      // the model writes a summary
	again   time.Time // when a failed request is tried again, zero for not
	ended   int       // the last turn whose end was shown
}

func newTranscript() *transcript { return &transcript{tools: map[string]*block{}} }

func (t *transcript) add(b *block) *block {
	t.blocks = append(t.blocks, b)
	return b
}

func (t *transcript) remark(format string, args ...any) *block {
	return t.add(&block{kind: kindRemark, text: fmt.Sprintf(format, args...)})
}

// jobs gives the calls of which something runs in the background, the oldest first.
func (t *transcript) jobs() []*tool {
	var jobs []*tool
	for _, b := range t.blocks {
		if b.tool != nil && b.tool.busy() {
			jobs = append(jobs, b.tool)
		}
	}
	return jobs
}

// take adds an event.
func (t *transcript) take(e deshi.Event) {
	if t.copied > 0 && e.N > t.copied {
		t.settle()
	}
	t.seen = max(t.seen, e.N)
	switch b := e.Body.(type) {
	case deshi.Started:
		t.folder = b.Folder
		if t.copied = b.At; b.From != "" {
			t.remark("Forked from chat %s", b.From)
		}
	case deshi.OptionsChanged:
		t.changed(b)
	case deshi.TurnStarted:
		t.begin(b, e.Time)
	case deshi.Input:
		t.input(b)
	case deshi.Compacted:
		t.summing = false
		how := ""
		if b.Summary == "" {
			how = " without a summary"
		}
		t.remark("The chat was made shorter%s: %s tokens became %s", how, count(b.Before), count(b.After)).detail = b.Summary
	case deshi.Shrunk:
		t.remark("Left out of what the model gets: %d images and %d outputs", b.Images, b.Outputs)
	case deshi.TurnEnded:
		t.end(b)
	case deshi.RequestStarted, deshi.RequestVoid, deshi.Thinking, deshi.Text, deshi.Reply:
		t.exchange(b)
	case deshi.CommandStarted, deshi.Output, deshi.CommandResult, deshi.CommandEnded:
		t.work(b)
	default: // newer events, and a rewind, after which the chat is read anew
	}
}

// settle ends what was open where a fork was made: it goes on only in the other
// chat.
func (t *transcript) settle() {
	t.copied, t.running = 0, false
	for _, b := range t.blocks {
		if c := b.tool; c != nil && (c.busy() || c.how == howStarted || c.how == howWaiting) {
			c.how, c.left = "left in the other chat", false
			b.drawn = drawing{}
		}
	}
}

func (t *transcript) changed(o deshi.OptionsChanged) {
	t.options = o
	if o.Moved != "" {
		t.remark("The model is asked over %s now. The server refused %s", o.API, o.Moved)
	}
	if o.Refused == "" {
		return
	}
	instead := "the server's default"
	if o.Effort != "" {
		instead = "effort " + o.Effort
	}
	t.remark("The server didn't take effort %s. It goes on with %s", o.Refused, instead)
}

func (t *transcript) begin(b deshi.TurnStarted, at time.Time) {
	t.running, t.since, t.again, t.summing = true, at, time.Time{}, false
	switch b.Cause {
	case "":
	case "compact":
		t.remark("Making the chat shorter")
	default:
		t.remark("The model was asked again: %s", b.Cause)
	}
}

func (t *transcript) input(b deshi.Input) {
	text := b.Text
	if n := len(b.Images); n > 0 {
		text = strings.TrimSpace(fmt.Sprintf("%s\n[images: %d]", text, n))
	}
	if text != "" { // else it is only what deshi tells the model
		t.add(&block{kind: kindUser, text: text})
	}
	if b.Skill != nil {
		t.remark("With the skill %s", b.Skill.Name)
	}
}

func (t *transcript) end(b deshi.TurnEnded) {
	t.running, t.again, t.summing = false, time.Time{}, false
	for _, b := range t.blocks {
		if b.live {
			b.live, b.drawn = false, drawing{}
		}
	}
	if b.Turn != 0 && b.Turn == t.ended {
		return // it comes twice if it couldn't be written at first
	}
	t.ended = b.Turn
	switch {
	case b.Error != nil:
		t.add(&block{kind: kindFailure, text: b.Error.Error()})
	case b.How == "length":
		t.remark("The reply was cut at its length limit")
	case b.How == "refused":
		t.remark("The model refused")
	case b.How != howDone:
		t.remark("The turn was %s", b.How)
	}
}

// exchange takes what comes of one request.
func (t *transcript) exchange(body deshi.Body) {
	switch b := body.(type) {
	case deshi.RequestStarted:
		t.again, t.summing = time.Time{}, b.For == "compact"
	case deshi.Thinking:
		t.grow(kindThinking, b.Request, b.Text)
	case deshi.Text:
		t.grow(kindReply, b.Request, b.Text)
	case deshi.RequestVoid:
		t.drop(b.Request)
		t.again, t.summing = b.Again, false
		if !b.Again.IsZero() { // else the turn ends with the same error
			t.remark("%s. Trying again", strings.TrimRight(b.Error.Error(), "."))
		}
	case deshi.Reply:
		t.reply(b)
	default:
	}
}

// grow adds a piece to the block that comes in.
func (t *transcript) grow(k kind, request int64, piece string) {
	if t.summing {
		return // Compacted shows it
	}
	var b *block
	if n := len(t.blocks); n > 0 {
		b = t.blocks[n-1]
	}
	if b == nil || !b.live || b.kind != k || b.request != request {
		b = t.add(&block{kind: k, request: request, live: true})
	}
	b.drawn = drawing{}
	if k == kindThinking {
		b.text = "Thinking"
		b.detail += piece
		return
	}
	b.text += piece
}

// drop takes away what was shown of a request before it was complete. It says
// whether its thinking was open.
func (t *transcript) drop(request int64) (open bool) {
	var kept []*block
	for _, b := range t.blocks {
		if b.live && b.request == request {
			open = open || b.open
			continue
		}
		kept = append(kept, b)
	}
	t.blocks = kept
	return open
}

func (t *transcript) reply(b deshi.Reply) {
	open := t.drop(b.Request) // the reply has all of it, the pieces may not
	if b.Thinking != "" {
		t.add(&block{kind: kindThinking, text: "Thinking", detail: b.Thinking, request: b.Request, open: open})
	}
	if strings.TrimSpace(b.Text) != "" {
		t.add(&block{kind: kindReply, text: b.Text, request: b.Request})
	}
	for _, c := range b.Calls {
		command := c.Command
		if command == "" {
			command = string(c.Input)
		}
		t.tools[c.Call] = t.add(&block{kind: kindTool, request: b.Request, tool: &tool{
			call: c.Call, name: c.Tool, command: command, how: howWaiting,
		}})
	}
}

// work takes what comes of a call.
func (t *transcript) work(body deshi.Body) {
	var c *tool
	of := func(call string) *tool {
		b := t.tools[call]
		if b == nil { // after a rewind a command can outlive the reply that asked for it
			b = t.add(&block{kind: kindTool, tool: &tool{call: call}})
			t.tools[call] = b
		}
		b.drawn = drawing{}
		return b.tool
	}
	switch b := body.(type) {
	case deshi.CommandStarted:
		c = of(b.Call)
		c.how, c.started = howStarted, b.Started
		if b.Command != "" {
			c.command = b.Command
		}
		if c.name = b.Tool; b.Server != "" {
			c.name = b.Server + "/" + b.Tool
		}
	case deshi.Output:
		of(b.Call).output.add(b.Offset, b.Data)
	case deshi.CommandResult:
		c = of(b.Call)
		c.how, c.exit, c.took, c.result, c.left, c.failed = b.How, b.Exit, b.Took, &b, b.Left, b.Failed
		c.job = c.busy()
	case deshi.CommandEnded:
		c = of(b.Call)
		c.how, c.left = b.How, b.Left
		if b.Exit != nil {
			c.exit = b.Exit
		}
		if b.Took > 0 {
			c.took = b.Took
		}
		if b.Reason != "" {
			t.remark("%s %s: %s", b.Call, b.How, b.Reason)
		}
	default:
	}
}

// tail is the end of what a command wrote. The file of the output has all.
type tail struct {
	data []byte
	next int64 // where in the output the next piece should start
}

// maxTail is how many bytes of output are kept for the screen.
const maxTail = 64 << 10

func (t *tail) add(offset int64, piece []byte) {
	if offset > t.next {
		t.data = append(t.data, "\n[...]\n"...)
	}
	t.data = append(t.data, piece...)
	t.next = offset + int64(len(piece))
	if len(t.data) > 2*maxTail { // not each time, since it copies
		t.data = append([]byte(nil), t.data[len(t.data)-maxTail:]...)
	}
}
