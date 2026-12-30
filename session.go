package deshi

import (
	"context"
	"iter"

	"github.com/afrase/deshi/internal/engine"
)

// Session is an open chat. It may be used by many at a time.
type Session struct {
	core *engine.Session
}

func session(s *engine.Session, err error) (*Session, error) {
	if s == nil {
		return nil, err
	}
	return &Session{core: s}, err
}

// Prompt is a message to the model.
type Prompt struct {
	ID     string // the host's own; it comes back in Input
	Text   string
	Images []Image
	Notes  []Note // what the host adds, kept apart from the user's words
	Cause  string // "" is the user; any other word comes back in TurnStarted, and leaves a question to the user open (Steer)

	// Slash is the user's own words in Text, which may begin with /name of a skill, as
	// in "/proof the rye page". The model gets the text of that skill then, as it is
	// now, and Text as it stands. Give it only for what the user typed, without what
	// the program put in front. A name that no skill has is no command. "" if no skill
	// may be named.
	Slash string
}

// Image holds a picture's bytes in Data and its media type in Type, as
// "image/png". Servers accept PNG, JPEG, GIF or WebP and set their own
// size limits. A picture refused once is refused with every later message too.
type Image = engine.Image

// Note is a fact for the model that the user didn't write. The model gets it
// as a block with Kind as the tag name and Attrs as name/value pairs. For
// example, Kind "open file" becomes <open_file>. Text starts on a new line.
type Note = engine.Note

// Answer holds the model's Text and the Usage of all requests it took.
type Answer = engine.Answer

// Command is a command that was left running, or whose processes were.
type Command = engine.Command

// Info gives what a list shows of the chat.
func (s *Session) Info() Info {
	return s.core.Info()
}

// Options gives the picked model.
func (s *Session) Options() Options {
	return Options(s.core.Options())
}

// SetOptions picks the model that is asked from the next message on. While a
// turn runs it is ErrRunning, and a *BusyError while another program works in
// the chat.
//
// If the server refuses the effort, OptionsChanged reports the lower level
// it took instead, or an empty effort for the server's default.
func (s *Session) SetOptions(ctx context.Context, o Options) error {
	return s.core.SetOptions(ctx, engine.Options(o))
}

// Send starts a turn. It returns once the message is in the log, or with an
// error if the chat did not take it: ErrRunning while a turn runs, a
// *BusyError while another program works in the chat, a *SkillError if
// Prompt.Slash names a skill that is turned off or broken.
func (s *Session) Send(ctx context.Context, p Prompt) error {
	return s.core.Send(ctx, engine.Prompt(p))
}

// Continue starts a turn without a new message, after one that failed, was
// stopped or was cut off. The model gets the chat as it is, and only if it
// had the last word a note that it should go on. If that turn was to make the
// chat shorter, it is begun again. The errors are those of Send.
func (s *Session) Continue(ctx context.Context) error {
	return s.core.Continue(ctx)
}

// Close ends the turn that runs, every command of the chat and every server that
// was started for it, and returns
// when that is in the log. If ctx is done first it goes on by itself.
func (s *Session) Close(ctx context.Context) error {
	return s.core.Close(ctx)
}

// Ask puts one question on top of the chat and gives the answer. The chat
// doesn't change: nothing is written, no command is run and no event comes of
// it. While a turn runs, here or in another program, the question is about all
// before that turn.
//
// A busy server is asked again as in a turn. If it refuses the request, that is
// tried again without new pictures and what the server never said that the
// model takes, and once without half of the old images and outputs, or without
// all old images if it names those. An error of the server is an *Error, and
// beside it the Answer has the usage so far.
func (s *Session) Ask(ctx context.Context, text string) (Answer, error) {
	return s.core.Ask(ctx, text)
}

// Steer puts a message into the turn that runs. It returns when the message
// is in the log (true) or the turn has ended without it (false): then Send
// it. It may name a skill as in Send. With an error the chat doesn't have the message either, also when ctx
// was done first.
//
// The model gets it with the next request: after the commands of its last
// reply, before the next try of a failed one, or in one more request if the
// model was just done. No command is ended for it, but one that runs for ten
// more seconds goes on in the background. A call to a tool server is waited for,
// and one that asks the user something is taken back at once. A message with a
// Cause isn't the user's: it waits until they have answered. A turn that only
// makes the chat shorter takes no message.
func (s *Session) Steer(ctx context.Context, p Prompt) (taken bool, err error) {
	return s.core.Steer(ctx, engine.Prompt(p))
}

// Stop ends the turn that runs, and returns when its end is in the log and
// its command is gone, with all that this one started. What was left running
// before goes on, and nothing starts by itself until the next message. In a
// quiet chat Stop does nothing.
//
// A call to a tool server ends at once, whatever the server does with it. The
// command is asked to end and killed two seconds later. An error names
// the processes that live on even then: Running has them, and StopCommand
// may try again. If ctx is done first, the turn ends all the same.
//
// While another program works in the chat, the error is a *BusyError.
func (s *Session) Stop(ctx context.Context) error {
	return s.core.Stop(ctx)
}

// Running gives the commands that were left running, the oldest first.
func (s *Session) Running() []Command {
	return s.core.Running()
}

// StopCommand ends a command, with all that it started, and returns when it
// is gone. The model learns of it with its next request; no turn starts. That
// the command has ended already is no error, but a call to a tool server that is
// under way is one: only Stop ends that. If another program works in the chat,
// the error is a *BusyError.
func (s *Session) StopCommand(ctx context.Context, call string) error {
	return s.core.StopCommand(ctx, call)
}

// Compact makes the chat shorter: from then on the model gets one message
// with a summary instead of all that was said. It is a turn of its own, with
// the cause "compact", and returns when that has begun. Nothing is deleted.
//
// The model writes the summary, and hint says what it should keep. With plain
// it isn't asked: a list of the user's messages stands for the summary then.
// That sends nothing and needs neither a model nor a connection, so it is the
// way out of a chat that a server refuses for whatever reason.
//
// The errors are those of Send.
func (s *Session) Compact(ctx context.Context, hint string, plain bool) error {
	return s.core.Compact(ctx, hint, plain)
}

// Rewind goes back to an earlier point of the chat. at is the N of an event
// that History gives:
//
//   - An Input: to just before that message. Rewind returns its text, images
//     and ID, and in Slash the skill that it named, so that it can be written anew.
//   - A RequestStarted, Reply, CommandStarted, CommandResult or CommandEnded: to
//     just after the reply with all its commands.
//   - A Rewound: to just before that one, which undoes it.
//
// Anything else is ErrPoint, and so is a point that is no longer in the chat.
// While a turn runs the error is ErrRunning, and a *BusyError while another
// program works in the chat.
//
// Nothing is deleted, no file is changed back and no command is stopped. The
// model is told with the next message if commands ran in the part that is
// gone. Until then nothing starts by itself.
func (s *Session) Rewind(ctx context.Context, at int64) (Prompt, error) {
	p, err := s.core.Rewind(ctx, at)
	return Prompt(p), err
}

// Fork makes a second chat that has everything up to a point of this one, and
// opens it. at is an event as for Rewind. 0 is all that has finished: while a
// turn runs, all before that turn. folder is where the commands of the new
// chat run, an absolute path; "" is the same as here.
//
// This chat is only read, so it may be in the middle of a turn, or in use by
// another program. Its commands stay its own: the new chat doesn't list, stop
// or wait for them. From the time of the fork on, the chats have nothing in
// common, and either can be deleted. The new one has the model that is picked
// here now.
//
// Its events begin with a Started that says where it comes from. All up to
// Started.At is copied, and what was open there is over.
func (s *Session) Fork(ctx context.Context, at int64, folder string) (*Session, error) {
	return session(s.core.Fork(ctx, at, folder))
}

// Events gives the log from event n on, parts that were rewound too, and goes
// on live with the passing events between them. It ends when the chat is
// closed, or with an error when ctx is done. A reader may be as slow as it
// likes: it misses passing events then, and no others.
//
// What another program adds from now on comes when this one looks at the log
// again, as it does for History and before a turn.
func (s *Session) Events(ctx context.Context, n int64) iter.Seq2[Event, error] {
	return s.core.Events(ctx, n)
}

// History gives the events of the chat as it stands, without what was
// rewound, also what another program has added so far. To go on from there, ask
// Events for what comes after the highest number in it.
func (s *Session) History(ctx context.Context) iter.Seq2[Event, error] {
	return s.core.History(ctx)
}
