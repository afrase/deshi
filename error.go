package deshi

import "github.com/afrase/deshi/internal/engine"

var (
	// ErrRunning means that a turn runs, so the chat takes no other now.
	ErrRunning = engine.ErrRunning
	// ErrPoint means that an event is no point to go back to: it isn't in the
	// chat as it stands, or its step isn't finished. Nothing was changed.
	ErrPoint = engine.ErrPoint
	// ErrClosed means that Close was called.
	ErrClosed = engine.ErrClosed
	// ErrNotKept comes from SignIn when the user is signed in, but only until the
	// program ends: the system has no key store, or that could not take it.
	ErrNotKept = engine.ErrNotKept
)

// BusyError means that another program works in the chat, or has left a
// command running in it. Nothing was changed.
type BusyError = engine.BusyError

// SignInError says that an MCP server wants the user to sign in, and that it did
// nothing before that. Harness.SignIn is for that.
type SignInError = engine.SignInError

// ErrorKind says what went wrong, in a word a program can act on.
type ErrorKind = engine.ErrorKind

// The kinds of an Error. More may come.
const (
	KindNoKey       = engine.KindNoKey       // no key is stored, or its variable is not set; nothing was sent
	KindKeyStore    = engine.KindKeyStore    // the system's store didn't give the key; nothing was sent
	KindKeyRefused  = engine.KindKeyRefused  // the key is wrong or was revoked
	KindNoMoney     = engine.KindNoMoney     // credit or a spending limit is used up
	KindNotAllowed  = engine.KindNotAllowed  // the key may not do this
	KindNotFound    = engine.KindNotFound    // no such model or address
	KindTooBig      = engine.KindTooBig      // the chat is too long for the model or the server
	KindRefused     = engine.KindRefused     // the server found something wrong in the request
	KindRateLimit   = engine.KindRateLimit   // too many requests for now
	KindOverloaded  = engine.KindOverloaded  // the server is too busy
	KindServerError = engine.KindServerError // the server failed
	KindBroken      = engine.KindBroken      // the connection dropped, went silent or gave half a reply
	KindUnreachable = engine.KindUnreachable // there was no connection
	KindCertificate = engine.KindCertificate // the server's certificate is bad

	KindNotWritten  = engine.KindNotWritten  // the chat could not be written to the disk
	KindInterrupted = engine.KindInterrupted // the program or the turn ended before the reply did
	KindNoSummary   = engine.KindNoSummary   // the model was asked for one and wrote none
	KindNoAnswer    = engine.KindNoAnswer    // the model was asked a question and gave no answer
	KindInternal    = engine.KindInternal    // a fault in this program
)

// Error is why a try or a turn failed. Kind classifies the failure. Status
// is the HTTP status, zero if there was no response. Message is what the
// server said, and Param is the request field it named, if any.
type Error = engine.Error
