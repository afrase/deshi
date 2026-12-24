package deshi

import "time"

// Event is one thing that happened in a chat. It is a record of the log,
// so a chat that is opened again gives the same events as it did live.
type Event struct {
	N    int64 // its place in the log
	Time time.Time
	Body Body
}

// Body is what happened: one of the types below, by value.
type Body interface{ event() }

// Started is the first event of every chat.
type Started struct {
	ID     string
	Folder string
	From   string // the chat it was forked from; "" for none
	At     int64  // the last event that was copied from there
}

// Limits are what is known of a model's size, in tokens. 0 is unknown.
type Limits struct{ Window, Output int64 }

// OptionsChanged gives the model that is asked from here on.
type OptionsChanged struct {
	Connection, Model string
	Effort            string // "" is the server's default
	Limits            Limits
}

// TurnStarted begins a turn. All up to its TurnEnded belongs to it.
type TurnStarted struct {
	Turn    int
	Cause   string // "" is the user
	Program string // that runs the turn
}

// Input is a message to the model.
type Input struct {
	ID      string // the host's own; "" if it gave none
	Text    string
	Images  []InputImage
	Notes   []string // what the host and the harness add, with their tags
	Steered bool     // it went into a turn that was running
}

// InputImage is an image as it is kept.
type InputImage struct {
	Type string // its media type
	File string // relative to the chat's folder
}

// RequestStarted is one try to get a reply. Its N names the reply.
type RequestStarted struct {
	Bytes int64
	For   string // "turn", or "compact" for a summary
}

// RequestVoid says that a try got no reply, and that what was shown of it
// is void.
type RequestVoid struct {
	Request int64
	Error   Error
	Usage   *Usage    // nil if the server didn't say
	Again   time.Time // when the next try starts; zero for none
}

// ErrorKind says what went wrong, in a word a program can act on.
type ErrorKind string

// Error is why a try or a turn failed.
type Error struct {
	Kind       ErrorKind
	Status     int
	Code       string
	Message    string // the server's words
	RequestID  string
	RetryAfter time.Duration
}

// Usage counts tokens. Input is without what was read from the cache or
// written to it.
type Usage struct {
	Input, CacheRead, CacheWrite, Output int64

	Thinking int64   // the part of Output that was thinking; 0 if not said
	Cost     float64 // 0 if the server said none
}

// Reply is a complete reply, or the part that was there at a Stop.
type Reply struct {
	Request  int64 // the N of its RequestStarted
	Text     string
	Thinking string
	Calls    []Call
	Stop     string // end, tool_use, length, window or refusal; "" if it was cut
	Cut      bool
	Usage    *Usage // nil if the server didn't say
}

// Call is a command the model asks for.
type Call struct {
	Call    string // its id in this chat: c1, c2 and so on
	Command string
}

// CommandStarted says that a command runs.
type CommandStarted struct {
	Call, Command string
	PID           int
	Started       time.Time // by the process table
	Output        string    // its output file, relative to the chat's folder
}

// CommandResult is what the model is told of a command. Each Call gets one.
type CommandResult struct {
	Call string
	How  string // ended, running, stopped, not run or unknown
	Exit *int   // nil if there is none
	Took time.Duration
	Text string // what the model gets
	Left bool   // it ended, but processes it started live on
}

// CommandEnded is the end of a command that went on in the background, or
// of what a command left behind.
type CommandEnded struct {
	Call string
	How  string // ended, stopped or unknown
	Exit *int   // nil if there is none
	Took time.Duration
}

// Shrunk says that old images and outputs were taken out of what the model
// is sent. They are still in the chat.
type Shrunk struct {
	Why             string
	Images, Outputs int   // how many were taken out
	Before, After   int64 // bytes
}

// Compacted says that the model now has Text instead of all before it, with
// the instruction files and the images of a turn that goes on.
type Compacted struct {
	Request       int64  // the N of the RequestStarted that got the summary; 0 if plain
	By            string // user or harness
	How           string // model, or plain for one that asked no model
	Text          string
	Before, After int64  // tokens
	Usage         *Usage // nil if the server didn't say, or wasn't asked
}

// Rewound says that the chat is again as it was after event To. A turn
// that was open there is over.
type Rewound struct {
	To   int64
	Undo bool // it took back the Rewound at To+1
}

// TurnEnded ends a turn.
type TurnEnded struct {
	Turn  int
	How   string // done, stopped, refused, length, interrupted or failed
	Error *Error // set if it failed
}

func (Started) event()        {}
func (OptionsChanged) event() {}
func (TurnStarted) event()    {}
func (Input) event()          {}
func (RequestStarted) event() {}
func (RequestVoid) event()    {}
func (Reply) event()          {}
func (CommandStarted) event() {}
func (CommandResult) event()  {}
func (CommandEnded) event()   {}
func (Shrunk) event()         {}
func (Compacted) event()      {}
func (Rewound) event()        {}
func (TurnEnded) event()      {}
