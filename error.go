package deshi

import (
	"errors"
	"fmt"
	"time"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/log"
)

var (
	// ErrRunning means that a turn runs, so the chat takes no other now.
	ErrRunning = errors.New("a turn is running")
	// ErrClosed means that Close was called.
	ErrClosed = errors.New("it is closed")
)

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

	KindNotWritten ErrorKind = "not written" // the chat could not be written to the disk
	KindInternal   ErrorKind = "internal"    // a fault in this program
)

// Error is why a try or a turn failed.
type Error struct {
	Kind       ErrorKind     `json:"kind"`
	Status     int           `json:"status,omitempty"` // of the server's answer; 0 if there was none
	Code       string        `json:"code,omitempty"`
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
		Kind: ErrorKind(e.Kind), Status: e.Status, Code: e.Code, Message: e.Message,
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
		Kind: string(e.Kind), Status: e.Status, Code: e.Code, Message: e.Message,
		RequestID: e.RequestID, RetryAfter: e.RetryAfter.Milliseconds(),
	}
}

func notWritten(err error) *log.Error {
	return &log.Error{Kind: string(KindNotWritten), Message: err.Error()}
}

// errFault stands for a panic. What the panic said goes to Config.Log only.
var errFault = errors.New("a fault in the program: its own log says more")
