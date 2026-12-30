package deshi

import (
	"github.com/afrase/deshi/internal/engine"
	"github.com/afrase/deshi/internal/report"
)

// Event is one thing that happened in a chat. One with a number is a record
// of the log, so a chat that is opened again gives the same events as it did
// live. The others are Text, Thinking and Output, which are only for a
// screen, and the TurnEnded of a turn that could not be written down.
//
// N is the record number, or zero for a passing event. MarshalJSON writes
// N, Time, the event type and the fields of Body as one flat object.
type Event = engine.Event

// Body is what happened: one of the types below, by value.
type Body = engine.Body

// Started is the first event of every chat.
type Started = engine.Started

// OptionsChanged gives the model that is asked from here on. In the middle of a
// turn it comes before the reply to the first request that was made so.
type OptionsChanged = engine.OptionsChanged

// TurnStarted begins a turn. All up to its TurnEnded belongs to it.
type TurnStarted = engine.TurnStarted

// Input is a message to the model.
type Input = engine.Input

// InputSkill is a skill as it was when a message named it.
type InputSkill = engine.InputSkill

// InputImage is an image to the model as it is kept.
type InputImage = engine.InputImage

// RequestStarted is one try to get a reply. Its N names the reply.
type RequestStarted = engine.RequestStarted

// RequestVoid says that a try got no reply, or no summary if it was for one,
// and that what was shown of it is void.
type RequestVoid = engine.RequestVoid

// Usage counts tokens. Input is without what was read from the cache or
// written to it. Thinking is part of Output. Cost is what the server
// reported, separate from Estimate.
type Usage = report.Usage

// Reply is a complete reply, or the part that was there at a Stop.
type Reply = engine.Reply

// Call is a command the model asks for, or another tool. The tool mcp calls a
// tool of a server, or only looks up what there is: then no CommandStarted comes,
// just the CommandResult.
type Call = engine.Call

// CommandStarted says that a command or tool runs. Only a shell command
// has a PID. A local view_image call has a Tool but no Server.
type CommandStarted = engine.CommandStarted

// CommandResult is what the model is told of a call. Each Call gets one. Text is
// for the model only, and its form may change: a host shows the other fields.
type CommandResult = engine.CommandResult

// CommandEnded is the end of a command that went on in the background, or
// of what a command left behind.
type CommandEnded = engine.CommandEnded

// Shrunk says that old images and outputs were taken out of what the model
// is sent. They are still in the chat. New says that it is only pictures that
// calls just gave, and that the server didn't take. Why is ShrinkByModel
// for a selection by the model, otherwise the reason for a retry.
type Shrunk = engine.Shrunk

// Compacted says that the model now has Text instead of all before it, with
// the instruction files and the images of a turn that goes on. Text is for the
// model only, and its form may change. A host shows Summary.
type Compacted = engine.Compacted

// Rewound says that the chat is again as it was after event To. A turn
// that was open there is over.
type Rewound = engine.Rewound

// TurnEnded ends a turn. If it could not be written to the log it has no
// number, and comes again with one when a write works.
type TurnEnded = engine.TurnEnded

// Text is a piece of a reply that is coming in. The Reply has all of it, so
// a reader that is too slow may miss some.
type Text = engine.Text

// Thinking is a piece of the thinking before a reply, like Text.
type Thinking = engine.Thinking

// Output is what a command has just written. A piece may start further on
// than the last one ended: the output file has all. MarshalJSON writes
// Data as text.
type Output = engine.Output
