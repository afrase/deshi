// Package log keeps a chat on disk: one append-only file of records, one
// JSON object to a line. It knows the format and the file, and nothing
// about what the records mean to a model.
package log

import (
	"encoding/json"
	"time"
)

// Version is the format this code writes. A chat with a higher one can
// only be read. A chat keeps the one it began with: those of format 1 have a
// single tool, in Session.Tool, and go on.
// Format 3 adds non-shell tools without a server. Earlier programs would
// try to run those as shell commands and recover them as processes.
// Format 4 renders environment and instruction blocks. Earlier programs
// would silently change the input covered by signed reasoning.
// Format 5 groups the generated blocks in one context part. Older
// programs would split them when continuing a chat.
const Version = 5

// Record is one line of the log.
type Record struct {
	N    int64 // its place, from 1, without gaps
	Time time.Time
	Body Body
}

// Body is what a record says: one of the types below, or Unknown.
type Body interface{ kind() string }

// Session is the first line. System and the tools stay as the chat got them,
// because a change would make the model's earlier reasoning invalid.
type Session struct {
	V           int    `json:"v"`
	ID          string `json:"id"`
	Folder      string `json:"folder"`
	From        *From  `json:"from,omitempty"`
	First       *First `json:"first,omitempty"`
	System      string `json:"system"`
	Environment string `json:"environment,omitempty"` // system and start date; empty for legacy chats and their forks
	Tool        Tool   `json:"tool,omitzero"`         // of a chat that began in format 1, or of its fork
	Tools       []Tool `json:"tools,omitempty"`
}

// Original gives the chat whose request prefix every fork must reproduce.
func (s Session) Original() First {
	if s.First != nil {
		return *s.First
	}
	return First{ID: s.ID, Folder: s.Folder, V: s.V}
}

// Offered gives the tools that the model is told of.
func (s Session) Offered() []Tool {
	if len(s.Tools) > 0 {
		return s.Tools
	}
	return []Tool{s.Tool}
}

// From says what a fork was copied from. Every command and turn up to At
// belongs to that chat.
type From struct {
	ID       string `json:"id"`
	At       int64  `json:"at"`
	Commands bool   `json:"commands,omitempty"` // commands ran there after At
}

// First keeps the cache key, initial folder and input format across forks.
type First struct {
	ID     string `json:"id"`
	Folder string `json:"folder"`
	V      int    `json:"v,omitempty"` // zero for forks made before format 5
}

// Bash is the name of the tool that a call without one is for.
const Bash = "bash"

// MCP is the single tool for all tool servers.
const MCP = "mcp"

// ViewImage reads a local picture without a shell or server.
const ViewImage = "view_image"

// Tool is a tool as the model is told of it. It goes into a request as it is.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Schema      json.RawMessage `json:"input_schema,omitempty"`
}

// Options is the picked model with what was known of it then.
type Options struct {
	Connection string   `json:"connection"`
	API        string   `json:"api"`
	URL        string   `json:"url"`
	Model      string   `json:"model"`
	Effort     string   `json:"effort,omitempty"`
	Window     int64    `json:"window,omitempty"`     // tokens; 0: unknown
	Output     int64    `json:"output,omitempty"`     // tokens; 0: unknown
	Asked      int64    `json:"asked,omitempty"`      // tokens to ask for in place of Output, a try of our own; 0: none was changed
	Adaptive   bool     `json:"adaptive,omitempty"`   // adaptive thinking is asked for
	Unsure     bool     `json:"unsure,omitempty"`     // the server doesn't say whether the model takes Adaptive
	Efforts    []string `json:"efforts,omitzero"`     // as the server lists them; nil: it doesn't
	Choices    []string `json:"choices,omitempty"`    // other choices when the server hasn't confirmed the effort
	Refused    string   `json:"refused,omitempty"`    // the original pick, before trying lower levels or the default
	Named      []string `json:"named,omitempty"`      // those it named then
	Without    []string `json:"without,omitempty"`    // fields that it doesn't take
	AutoCache  bool     `json:"auto_cache,omitempty"` // leave caching to the server; omit cache_control
	Cache      string   `json:"cache,omitempty"`      // for how long it is asked to; "" is the server's default
	Moved      string   `json:"moved,omitempty"`      // over which API before, and how the server refused the model there
}

// Turn begins a turn.
type Turn struct {
	Turn    int    `json:"turn"`
	Cause   string `json:"cause,omitempty"` // "" is the user
	Program string `json:"program,omitempty"`
	Hint    string `json:"hint,omitempty"` // what a summary should keep, if the turn asks for one
}

// Input is what the user and the harness say to the model.
type Input struct {
	ID      string   `json:"id,omitempty"` // the host's own
	Steered bool     `json:"steered,omitempty"`
	Notes   []string `json:"notes,omitempty"` // finished, with their tags
	Told    *Told    `json:"told,omitempty"`
	Skill   *Skill   `json:"skill,omitempty"` // that the user named; its text is the last of Notes
	Text    string   `json:"text,omitempty"`
	Files   []File   `json:"files,omitempty"`
	Images  []Image  `json:"images,omitempty"`
}

// Skill is a skill as it was when a message named it.
type Skill struct {
	Name string `json:"name"`
	File string `json:"file"`
}

// Told says what the notes of an input or a compaction told the model, so
// that nobody has to search their text for it.
type Told struct {
	Running   []string `json:"running,omitempty"`   // commands that run
	Ended     []string `json:"ended,omitempty"`     // commands that ended
	Elsewhere []string `json:"elsewhere,omitempty"` // commands of the chat this one was copied from
	Folder    string   `json:"folder,omitempty"`    // where commands run from here on
	LeftOut   bool     `json:"left_out,omitempty"`  // commands ran in a part that is left out
	// ContextPercent is the threshold reached as a percentage of CompactAt.
	ContextPercent int `json:"context_percent,omitempty"`
	// Servers are the tool servers by name. nil is one that is gone.
	Servers map[string]*Server `json:"servers,omitempty"`
	// Skills are the skills by name, each with a hash of its file. "" is one that is
	// gone. It isn't nil if there is a note on skills, whatever that says.
	SkillDisplay map[string]string `json:"skill_display,omitempty"` // whole, short or name
	Skills       map[string]string `json:"skills,omitzero"`
}

// Server says by two hashes which state of a tool server was told.
type Server struct {
	Display string `json:"display,omitempty"` // signatures, names, partial or server
	Entry   string `json:"entry,omitempty"`   // of how it is reached; "" for one of the host's own
	Tools   string `json:"tools,omitempty"`   // of its list; "": nobody had it yet
}

// File is an instruction file as it was read.
type File struct {
	Path string `json:"path"`
	Text string `json:"text"`
}

// Image is a picture in the chat's folder.
type Image struct {
	File  string `json:"file"` // relative to the chat's folder
	Type  string `json:"type"`
	Bytes int64  `json:"bytes"`
}

// The values of Request.For.
const (
	ForTurn    = "turn"
	ForCompact = "compact" // it asks for a summary
)

// Request is one try to get a reply.
type Request struct {
	Bytes int64  `json:"bytes"`
	For   string `json:"for"`
}

// Void marks a try that got no reply.
type Void struct {
	Request int64     `json:"request"`
	Error   Error     `json:"error"`
	Usage   *Usage    `json:"usage,omitempty"`
	Again   time.Time `json:"again,omitzero"` // when the next try starts
}

// Error is why a try or a turn failed.
type Error struct {
	Kind       string `json:"kind"`
	Status     int    `json:"status,omitempty"`
	Code       string `json:"code,omitempty"`
	Param      string `json:"param,omitempty"` // the field of the request that the server names
	Message    string `json:"message,omitempty"`
	RequestID  string `json:"request_id,omitempty"`
	RetryAfter int64  `json:"retry_after_ms,omitempty"`
}

// By names who made a reply: the API, the address and the model.
type By [3]string

// The values of Reply.Stop: the same words for every API.
const (
	StopEnd     = "end"      // it had said all
	StopToolUse = "tool_use" // it waits for its commands
	StopLength  = "length"   // at the longest reply allowed
	StopWindow  = "window"   // the window is full
	StopRefusal = "refusal"  // the model refused
)

// Reply is a complete answer, or the finished part of one that was cut.
type Reply struct {
	Request  int64  `json:"request"`
	By       By     `json:"by"`
	Stop     string `json:"stop,omitempty"`
	Cut      bool   `json:"cut,omitempty"` // it was stopped
	Text     string `json:"text"`
	Thinking string `json:"thinking,omitempty"` // for people; what goes back is in Raw
	Calls    []Call `json:"calls,omitempty"`
	// Half says that one more call had begun and never ended. It can't be
	// sent back, so it isn't among Calls.
	Half bool `json:"half,omitempty"`
	// Raw is the server's own JSON, to go back to the same server
	// untouched. A cut reply has none.
	Raw   json.RawMessage `json:"raw,omitempty"`
	Usage *Usage          `json:"usage,omitempty"`
}

// Call is a use of a tool that the model asked for: a command, or for any
// other tool than Bash its name and its arguments.
type Call struct {
	Call        string `json:"call"` // ours: c1, c2, ...
	ID          string `json:"id"`   // the server's
	Command     string `json:"command"`
	Description string `json:"description,omitempty"` // optional model text for the host, not a command
	Wait        int    `json:"wait,omitempty"`        // seconds; 0: not said
	Tool        string `json:"tool,omitempty"`        // "" is Bash
	// Input is a JSON object, as it came.
	Input json.RawMessage `json:"input,omitempty"`
	// Bad is what came instead of usable arguments. If it isn't a JSON
	// object, Raw holds {} for it.
	Bad string `json:"bad,omitempty"`
}

// Usage counts tokens. Input is without what the cache read or wrote.
type Usage struct {
	// Estimate is separate from Cost, which is only what a server reported.
	// PriceSource is "user", "listed" (by the server, with its models) or "catalog"
	// for an estimate, even one of zero.
	Estimate    float64 `json:"estimate,omitempty"`
	PriceSource string  `json:"price_source,omitempty"`
	Free        bool    `json:"free,omitempty"` // the server explicitly reported zero
	// Model is what the server calls the model that answered, if it isn't the one
	// that was asked for: that may be an alias.
	Model string `json:"model,omitempty"`

	Input          int64   `json:"input"`
	CacheRead      int64   `json:"cache_read"`
	CacheWrite     int64   `json:"cache_write"`
	CacheWriteHour int64   `json:"cache_write_1h,omitempty"` // the part of CacheWrite that is kept for an hour
	Output         int64   `json:"output"`
	Thinking       int64   `json:"thinking,omitempty"`
	Cost           float64 `json:"cost,omitempty"` // only if the server said one
}

// Command is a command that is about to run. Its process is there already, but
// waits until this is written. Start and PID together name it after a restart.
//
// Or it names a tool, with a server for MCP and none for a local read.
// These have no process here. The record precedes the call.
//
// So a call without this record did nothing.
type Command struct {
	Call    string    `json:"call"`
	Command string    `json:"command,omitempty"`
	Server  string    `json:"server,omitempty"` // "" for a local call
	Tool    string    `json:"tool,omitempty"`   // "" for a shell command
	PID     int       `json:"pid"`
	Start   time.Time `json:"start"` // process start or time of the tool call
	Out     string    `json:"out"`   // relative to the chat's folder
}

// The values of Result.How and Ended.How.
const (
	HowEnded   = "ended"
	HowRunning = "running" // handed over to the background
	HowStopped = "stopped"
	HowNotRun  = "not run"
	HowUnknown = "unknown" // cut off, it may or may not have finished
)

// Result is what the model gets for a call. Each call has exactly one.
type Result struct {
	// Observations only. None affects the model request.
	Clipped   bool   `json:"clipped,omitempty"`
	LookupMS  int64  `json:"lookup_ms,omitempty"`
	Starts    int    `json:"starts,omitempty"`
	StartupMS int64  `json:"startup_ms,omitempty"`
	Call      string `json:"call"`
	How       string `json:"how"`
	Exit      *int   `json:"exit,omitempty"`
	Took      int64  `json:"ms,omitempty"`
	Bytes     int64  `json:"bytes,omitempty"` // of the whole output
	Left      bool   `json:"left,omitempty"`  // it ended and left processes behind
	Text      string `json:"text"`
	JobBytes  int    `json:"job_bytes,omitempty"` // length of the running job block at the end of Text
	// Written are the parts of Text that the command or tool wrote itself, by
	// start and end. Between two of them something was left out. It is empty if
	// there are none, and nil if nobody said, as in older logs.
	Written [][2]int `json:"written,omitzero"`
	// Failed says that the tool itself reported an error.
	Failed bool    `json:"failed,omitempty"`
	Images []Image `json:"images,omitempty"` // the model gets them after the results
	// Named are images that only Text names.
	Named []string `json:"named,omitempty"`
	// Missed are the images and files that something went wrong with. Text says it
	// too, but may be cut there. A file of another type in Named isn't one of them.
	Missed []Missed `json:"missed,omitempty"`
	// Asks says that the call was a question to the user, put or not. What stands
	// behind it in the reply doesn't run.
	Asks bool `json:"asks,omitempty"`
	// Out is the output file if there is no Command record to name it, as for
	// a list of a server's tools.
	Out string `json:"out,omitempty"`
}

// Missed is an image or a file of a call that the model didn't get.
type Missed struct {
	File bool   `json:"file,omitempty"` // it is no image
	Why  string `json:"why,omitempty"`  // why the model got only its name; "" if it could not be kept
}

// Job gives the whole handoff, including how to stop the process groups.
// Never interpret a command's own output as a job notification.
func (r Result) Job() string {
	if r.How != HowRunning || r.JobBytes <= 0 || r.JobBytes > len(r.Text) {
		return ""
	}
	return r.Text[len(r.Text)-r.JobBytes:]
}

// Ended is the later end of a command, or of what it left behind. A command
// with Left gets a second one when that is gone too.
type Ended struct {
	At     time.Time `json:"at,omitzero"` // observed end, before output drains or the record waits for disk
	Call   string    `json:"call"`
	How    string    `json:"how"`
	Exit   *int      `json:"exit,omitempty"`
	Took   int64     `json:"ms,omitempty"`
	Left   bool      `json:"left,omitempty"`   // it left processes behind
	Reason string    `json:"reason,omitempty"` // why it was stopped, if not by the user
}

// Shrink takes old images and outputs out of what the model is sent, and
// with them all reasoning before this point.
type Shrink struct {
	Why string `json:"why"`
	// New says that Drop has only images that came with results after the last
	// reply. No reasoning was made with them, so all of it stays.
	New    bool   `json:"new,omitempty"`
	Drop   []Drop `json:"drop"`
	Before int64  `json:"before"` // bytes
	After  int64  `json:"after"`
}

// Drop is one thing taken out: an image of the input, compaction or result N,
// or without Image the text of the result N. Text stands in its place.
type Drop struct {
	N     int64  `json:"n"`
	Image *int   `json:"image,omitempty"`
	Text  string `json:"text"`
}

// The values of Compact.By and Compact.How.
const (
	CompactByUser    = "user"
	CompactByHarness = "harness"
	CompactModel     = "model"
	CompactPlain     = "plain" // no model was asked
)

// Compact starts the model's view anew with one finished message. Its files
// and images stand beside the text, as in an Input. So nobody has to search
// the text for the files, and the images can be sent and dropped later.
type Compact struct {
	CatalogBytes int      `json:"catalog_bytes,omitempty"`
	Request      int64    `json:"request,omitempty"` // that got the summary; 0: none was sent
	By           string   `json:"by"`
	How          string   `json:"how"`
	Told         *Told    `json:"told,omitempty"`
	Text         string   `json:"text"`
	Whole        string   `json:"whole,omitempty"` // the summary, if Text has only a part of it or had to change a tag in it
	More         []string `json:"more,omitempty"`  // notes that did not fit in Text, which points here
	Files        []File   `json:"files,omitempty"`
	Images       []Image  `json:"images,omitempty"`
	Before       int64    `json:"before,omitempty"` // tokens
	After        int64    `json:"after,omitempty"`
	Usage        *Usage   `json:"usage,omitempty"`
}

// Rewind says that from here on the chat is as it was after record To.
type Rewind struct {
	To   int64 `json:"to"`
	Undo bool  `json:"undo,omitempty"` // it takes back the rewind at To+1
}

// The values of End.How.
const (
	EndDone        = "done"
	EndStopped     = "stopped" // by the user
	EndRefused     = "refused" // by the model
	EndLength      = "length"  // the reply was too long
	EndInterrupted = "interrupted"
	EndFailed      = "failed" // Error says why
)

// End closes a turn.
type End struct {
	Turn  int    `json:"turn"`
	How   string `json:"how"`
	Error *Error `json:"error,omitempty"`
}

// Unknown is a record of a kind this version doesn't know. It keeps its
// place in the file and means nothing here.
type Unknown struct {
	Kind string `json:"-"`
}

func (Session) kind() string   { return "session" }
func (Options) kind() string   { return "options" }
func (Turn) kind() string      { return "turn" }
func (Input) kind() string     { return "input" }
func (Request) kind() string   { return "request" }
func (Void) kind() string      { return "void" }
func (Reply) kind() string     { return "reply" }
func (Command) kind() string   { return "command" }
func (Result) kind() string    { return "result" }
func (Ended) kind() string     { return "ended" }
func (Shrink) kind() string    { return "shrink" }
func (Compact) kind() string   { return "compact" }
func (Rewind) kind() string    { return "rewind" }
func (End) kind() string       { return "end" }
func (u Unknown) kind() string { return u.Kind }
