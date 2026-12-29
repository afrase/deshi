package engine

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/keys"
	"github.com/afrase/deshi/internal/log"
)

var (
	// ErrRunning means that a turn runs, so the chat takes no other now.
	ErrRunning = errors.New("a turn is running")
	// ErrPoint means that an event is no point to go back to: it isn't in the
	// chat as it stands, or its step isn't finished. Nothing was changed.
	ErrPoint = errors.New("the chat can't go back to there")
	// ErrClosed means that Close was called.
	ErrClosed = errors.New("it is closed")
	// ErrNotKept comes from SignIn when the user is signed in, but only until the
	// program ends: the system has no key store, or that could not take it.
	ErrNotKept = keys.ErrNotKept
)

// BusyError means that another program works in the chat, or has left a
// command running in it. Nothing was changed.
type BusyError struct {
	Program string // its Config.Program; "" if it gave none
	PID     int
	Since   time.Time
	Command string // the start of one that was left running; "" for none
}

func (e *BusyError) Error() string {
	s := "the chat is in use by " + cmp.Or(e.Program, "another program")
	if e.Command != "" {
		s += ": this runs there: " + e.Command
	}
	return s
}

// busy gives the error of a lock its public type.
func busy(err error) error {
	if e, ok := errors.AsType[*log.BusyError](err); ok {
		public := BusyError(e.Holder)
		return &public
	}
	return err
}

// SignInError says that an MCP server wants the user to sign in, and that it did
// nothing before that. Harness.SignIn is for that.
type SignInError struct {
	Server string // its name
	// Scopes are what the server wants to be allowed on top of what it is, in its
	// own words. nil if nobody is signed in.
	Scopes []string
	// Said is what the server itself says of it, in one line without a key, or "".
	Said string
	// Keyed says that it may be about a key instead: the server doesn't mention a
	// sign-in, and its entry has headers or a query, where people put one.
	Keyed bool

	cause error
}

func (e *SignInError) Error() string {
	text := e.Server + " needs a sign-in"
	switch {
	case len(e.Scopes) > 0: // that says it all
		return e.Server + " needs a new sign-in that allows " + strings.Join(e.Scopes, " ")
	case e.Keyed:
		text = e.Server + " did not take the key in its entry, or needs a sign-in"
	}
	return text + itSays(e.Said)
}

// itSays adds the words of a server, if they are more than the name of the status.
func itSays(words string) string {
	if words == "" || strings.EqualFold(words, http.StatusText(http.StatusUnauthorized)) {
		return ""
	}
	return ". It says: " + words
}

func (e *SignInError) Unwrap() error { return e.cause }

// stuckError names processes that could not be ended.
func stuckError(pids []int) error {
	if len(pids) == 0 {
		return nil
	}
	return fmt.Errorf("these processes could not be ended: %s", strings.Trim(fmt.Sprint(pids), "[]"))
}

// ErrorKind says what went wrong, in a word a program can act on.
type ErrorKind string

// The kinds of an Error. More may come.
const (
	KindNoKey       = ErrorKind(api.NoKey)       // no key is stored, or its variable is not set; nothing was sent
	KindKeyStore    = ErrorKind(api.KeyStore)    // the system's store didn't give the key; nothing was sent
	KindKeyRefused  = ErrorKind(api.KeyRefused)  // the key is wrong or was revoked
	KindNoMoney     = ErrorKind(api.NoMoney)     // credit or a spending limit is used up
	KindNotAllowed  = ErrorKind(api.NotAllowed)  // the key may not do this
	KindNotFound    = ErrorKind(api.NotFound)    // no such model or address
	KindTooBig      = ErrorKind(api.TooBig)      // the chat is too long for the model or the server
	KindRefused     = ErrorKind(api.Refused)     // the server found something wrong in the request
	KindRateLimit   = ErrorKind(api.RateLimit)   // too many requests for now
	KindOverloaded  = ErrorKind(api.Overloaded)  // the server is too busy
	KindServerError = ErrorKind(api.ServerError) // the server failed
	KindBroken      = ErrorKind(api.Broken)      // the connection dropped, went silent or gave half a reply
	KindUnreachable = ErrorKind(api.Unreachable) // there was no connection
	KindCertificate = ErrorKind(api.Certificate) // the server's certificate is bad

	KindNotWritten  ErrorKind = "not written" // the chat could not be written to the disk
	KindInterrupted ErrorKind = "interrupted" // the program or the turn ended before the reply did
	KindNoSummary   ErrorKind = "no summary"  // the model was asked for one and wrote none
	KindNoAnswer    ErrorKind = "no answer"   // the model was asked a question and gave no answer
	KindInternal    ErrorKind = "internal"    // a fault in this program
)

// Error is why a try or a turn failed.
type Error struct {
	Kind       ErrorKind     `json:"kind"`
	Status     int           `json:"status,omitempty"` // of the server's answer; 0 if there was none
	Code       string        `json:"code,omitempty"`
	Param      string        `json:"param,omitempty"`   // the field of the request that the server names
	Message    string        `json:"message,omitempty"` // the server's words
	RequestID  string        `json:"request_id,omitempty"`
	RetryAfter time.Duration `json:"retry_after_ns,omitempty"`
}

func (e *Error) Error() string {
	s := string(e.Kind)
	if e.Status != 0 {
		s += fmt.Sprintf(" (%d)", e.Status)
	}
	if e.Message != "" {
		s += ": " + e.Message
	}
	return s
}

func errorOf(e *log.Error) *Error {
	if e == nil {
		return nil
	}
	return &Error{
		Kind: ErrorKind(e.Kind), Status: e.Status, Code: e.Code, Param: e.Param, Message: e.Message,
		RequestID: e.RequestID, RetryAfter: ms(e.RetryAfter),
	}
}

// logged puts an error in the log's form. One that isn't an api.Error is a
// fault of this program or of its files.
func logged(err error) *log.Error {
	e, ok := errors.AsType[*api.Error](err)
	if !ok {
		return &log.Error{Kind: string(KindInternal), Message: err.Error()}
	}
	return &log.Error{
		Kind: string(e.Kind), Status: e.Status, Code: e.Code, Param: e.Param, Message: e.Message,
		RequestID: e.RequestID, RetryAfter: e.RetryAfter.Milliseconds(),
	}
}

func notWritten(err error) *log.Error {
	return &log.Error{Kind: string(KindNotWritten), Message: err.Error()}
}

// errFault stands for a panic. What the panic said goes to Config.Log only.
var errFault = errors.New("a fault in the program: its own log says more")
