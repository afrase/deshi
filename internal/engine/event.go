package engine

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/afrase/deshi/internal/report"
)

// Event is one thing that happened in a chat. One with a number is a record
// of the log, so a chat that is opened again gives the same events as it did
// live. The others are Text, Thinking and Output, which are only for a
// screen, and the TurnEnded of a turn that could not be written down.
type Event struct {
	N    int64 // its place in the log; 0 if it has none
	Time time.Time
	Body Body
}

// Body is what happened: one of the types below, by value.
type Body interface{ event() string }

// MarshalJSON writes one flat object: the number and the time, a word for
// the type, as "reply", and then the fields of the body.
func (e Event) MarshalJSON() ([]byte, error) {
	head, err := json.Marshal(struct {
		N     int64     `json:"n,omitempty"`
		Time  time.Time `json:"time"`
		Event string    `json:"event"`
	}{e.N, e.Time, e.Body.event()})
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(e.Body)
	if err != nil || string(body) == "{}" {
		return head, err
	}
	head[len(head)-1] = ',' // {head} and {body} become {head,body}
	return append(head, body[1:]...), nil
}

// Started is the first event of every chat.
type Started struct {
	ID     string `json:"id"`
	Folder string `json:"folder"`
	From   string `json:"from,omitempty"` // the chat it was forked from; "" for none
	At     int64  `json:"at,omitempty"`   // the last event that was copied from there; a turn or a command that is open there is over here
}

// OptionsChanged gives the model that is asked from here on. In the middle of a
// turn it comes before the reply to the first request that was made so.
type OptionsChanged struct {
	Connection string `json:"connection"`
	Model      string `json:"model"`
	Effort     string `json:"effort,omitempty"` // "" is the server's default
	Limits     Limits `json:"limits,omitzero"`
	Refused    string `json:"refused,omitempty"` // an effort that was picked and that the server didn't take
	// Named are the last efforts the server named during the retries. They may be those of its
	// API and not all fit the model.
	Named []string `json:"named,omitempty"`
	API   API      `json:"api,omitempty"` // over which the model is asked
	// Moved is set if deshi has changed the API by itself, since the server didn't
	// take the model over the one before: that API, and the server's words. If it was
	// another chat that got them, it only says so.
	Moved string `json:"moved,omitempty"`
}

// TurnStarted begins a turn. All up to its TurnEnded belongs to it.
type TurnStarted struct {
	Turn    int    `json:"turn"`
	Cause   string `json:"cause,omitempty"`   // "" is the user, and "compact" a call of Compact
	Program string `json:"program,omitempty"` // that runs the turn
	Hint    string `json:"hint,omitempty"`    // that Compact was called with
}

// Input is a message to the model.
type Input struct {
	ID      string       `json:"id,omitempty"` // the host's own; "" if it gave none
	Text    string       `json:"text,omitempty"`
	Images  []InputImage `json:"images,omitempty"`
	Notes   []string     `json:"notes,omitempty"`   // what the host and the harness add, with their tags
	Steered bool         `json:"steered,omitempty"` // it went into a turn that was running
	Skill   *InputSkill  `json:"skill,omitempty"`   // that the user named with /name; its text is the last of Notes
}

// InputSkill is a skill as it was when a message named it.
type InputSkill struct {
	Name string `json:"name"`
	File string `json:"file"` // its SKILL.md
}

// InputImage is an image to the model as it is kept.
type InputImage struct {
	Type string `json:"type"` // its media type
	File string `json:"file"` // relative to the chat's folder
}

// RequestStarted is one try to get a reply. Its N names the reply.
type RequestStarted struct {
	Bytes int64  `json:"bytes"`
	For   string `json:"for"` // "turn", or "compact" for a summary
}

// RequestVoid says that a try got no reply, or no summary if it was for one, and that what was shown of it
// is void.
type RequestVoid struct {
	Request int64     `json:"request"`
	Error   Error     `json:"error"`
	Usage   *Usage    `json:"usage,omitempty"` // nil if the server didn't say
	Again   time.Time `json:"again,omitzero"`  // when it goes on, with another try or a shorter chat; zero if it doesn't
}

// Usage counts tokens in a request.
type Usage = report.Usage

// Reply is a complete reply, or the part that was there at a Stop.
type Reply struct {
	Request  int64  `json:"request"` // the N of its RequestStarted
	Text     string `json:"text"`
	Thinking string `json:"thinking,omitempty"`
	Calls    []Call `json:"calls,omitempty"`
	Stop     string `json:"stop,omitempty"` // end, tool_use, length, window or refusal; "" if it was cut
	Cut      bool   `json:"cut,omitempty"`
	Usage    *Usage `json:"usage,omitempty"` // nil if the server didn't say
}

// Call is a command the model asks for, or another tool. The tool mcp calls a
// tool of a server, or only looks up what there is: then no CommandStarted comes,
// just the CommandResult.
type Call struct {
	Call        string          `json:"call"` // its id in this chat: c1, c2 and so on
	Command     string          `json:"command"`
	Description string          `json:"description,omitempty"` // optional model text for the host, not a command
	Tool        string          `json:"tool,omitempty"`        // "" for a command; the chat need not have it
	Input       json.RawMessage `json:"input,omitempty"`       // the arguments of Tool, a JSON object; nil if it isn't one
}

// CommandStarted says that a command or tool runs. Only a shell command
// has a PID. A local view_image call has a Tool but no Server.
type CommandStarted struct {
	Call    string    `json:"call"`
	Command string    `json:"command"`
	Server  string    `json:"server,omitempty"` // "" for a local call
	Tool    string    `json:"tool,omitempty"`   // "" for a shell command
	PID     int       `json:"pid"`
	Started time.Time `json:"started"` // process start or time of the tool call
	Output  string    `json:"output"`  // its output file, relative to the chat's folder; a tool that says nothing leaves none
}

// CommandResult is what the model is told of a call. Each Call gets one. Text is
// for the model only, and its form may change: a host shows the other fields.
type CommandResult struct {
	Call string        `json:"call"`
	How  string        `json:"how"`            // ended, running, stopped, not run or unknown
	Exit *int          `json:"exit,omitempty"` // nil if there is none
	Took time.Duration `json:"took_ns"`
	Text string        `json:"text"`           // what the model gets
	Left bool          `json:"left,omitempty"` // it ended, but processes it started live on

	Failed bool         `json:"failed,omitempty"` // the tool reported an error
	Images []InputImage `json:"images,omitempty"`
	Output string       `json:"output,omitempty"` // its output file, if there is no CommandStarted to name it

	// Written is what the command or tool wrote itself, with nothing of deshi's
	// in it and without the last line break. For a lookup it is what was found.
	// It is nil if there was nothing. If it was too long there is more than one
	// part, and something was left out between each two: between two lines if
	// the first of them ends in a line break, else inside a line. A part may be "".
	// The output file has all of it.
	Written []string `json:"written,omitempty"`
	// Reason says for people why the call didn't run, broke off or was stopped,
	// why not all of its output is there, or what went wrong with an image or a
	// file of it, also with one in Files. It is "" for a stop by the user.
	Reason string `json:"reason,omitempty"`
	// Files are the images and other files a tool gave that the model got only
	// the names of, relative to the chat's folder.
	Files []string `json:"files,omitempty"`
}

// CommandEnded is the end of a command that went on in the background, or
// of what a command left behind.
type CommandEnded struct {
	Call   string        `json:"call"`
	How    string        `json:"how"`              // ended, stopped or unknown
	Exit   *int          `json:"exit,omitempty"`   // nil if there is none
	Took   time.Duration `json:"took_ns"`          // 0 if unknown
	Left   bool          `json:"left,omitempty"`   // processes it started live on; their end is another event
	Reason string        `json:"reason,omitempty"` // why it was stopped, if not by the user, or what is still wrong
}

// Shrunk says that old images and outputs were taken out of what the model
// is sent. They are still in the chat. New says that it is only pictures that
// calls just gave, and that the server didn't take. Why is ShrinkByModel
// for a selection by the model, otherwise the reason for a retry.
type Shrunk struct {
	New     bool   `json:"new,omitempty"`
	Why     string `json:"why"`
	Images  int    `json:"images"` // how many were taken out
	Outputs int    `json:"outputs"`
	Before  int64  `json:"before"` // bytes
	After   int64  `json:"after"`
}

// Compacted says that the model now has Text instead of all before it, with
// the instruction files and the images of a turn that goes on. Text is for the
// model only, and its form may change. A host shows Summary.
type Compacted struct {
	Request int64  `json:"request,omitempty"` // the N of the RequestStarted that got the summary; 0 if plain
	By      string `json:"by"`                // user or harness
	How     string `json:"how"`               // model, or plain for one that asked no model
	Text    string `json:"text"`
	Before  int64  `json:"before"` // tokens
	After   int64  `json:"after"`
	Usage   *Usage `json:"usage,omitempty"` // nil if the server didn't say, or wasn't asked
	// Summary is what the model wrote, also if Text has only a part of it. It is
	// "" if How is plain. An older log may have a closing tag in it as "< /summary>".
	Summary string `json:"summary,omitempty"`
}

// Rewound says that the chat is again as it was after event To. A turn
// that was open there is over.
type Rewound struct {
	To   int64 `json:"to"`
	Undo bool  `json:"undo,omitempty"` // it took back the Rewound at To+1
}

// TurnEnded ends a turn. If it could not be written to the log it has no
// number, and comes again with one when a write works.
type TurnEnded struct {
	Turn  int    `json:"turn"`
	How   string `json:"how"`             // done, stopped, refused, length, interrupted or failed
	Error *Error `json:"error,omitempty"` // set if it failed
}

// Text is a piece of a reply that is coming in. The Reply has all of it, so
// a reader that is too slow may miss some.
type Text struct {
	Request int64  `json:"request"` // the N of its RequestStarted
	Text    string `json:"text"`
}

// Thinking is a piece of the thinking before a reply, like Text.
type Thinking struct {
	Request int64  `json:"request"`
	Text    string `json:"text"`
}

// Output is what a command has just written. A piece may start further on
// than the last one ended: the output file has all.
type Output struct {
	Call   string
	Offset int64
	Data   []byte // never cut inside a character
}

// MarshalJSON writes the data as text.
func (o Output) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Call   string `json:"call"`
		Offset int64  `json:"offset"`
		Text   string `json:"text"`
	}{o.Call, o.Offset, strings.ToValidUTF8(string(o.Data), "\uFFFD")})
}

func (Started) event() string        { return "started" }
func (OptionsChanged) event() string { return "options" }
func (TurnStarted) event() string    { return "turn" }
func (Input) event() string          { return "input" }
func (RequestStarted) event() string { return "request" }
func (RequestVoid) event() string    { return "void" }
func (Reply) event() string          { return "reply" }
func (CommandStarted) event() string { return "command" }
func (CommandResult) event() string  { return "result" }
func (CommandEnded) event() string   { return "ended" }
func (Shrunk) event() string         { return "shrink" }
func (Compacted) event() string      { return "compact" }
func (Rewound) event() string        { return "rewind" }
func (TurnEnded) event() string      { return "end" }
func (Text) event() string           { return "text" }
func (Thinking) event() string       { return "thinking" }
func (Output) event() string         { return "output" }
