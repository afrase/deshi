package mcp

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
)

// Error is why a server could not be reached, or why it is not known what came
// of a call. Its text has no value of Config.Secrets in it.
type Error struct {
	Text string
	// NotRun says that a call surely did nothing. Without it the call may or may
	// not have been done.
	NotRun bool
	// Status is that of an answer over HTTP which was an error, 0 if there was none.
	Status int
	// Challenge has the WWW-Authenticate headers of such an answer, and Said its own
	// words, "" if it had none for people. They are in Text too.
	Challenge []string
	Said      string

	cause    error
	answered bool // the server said something, if only no
}

func (e *Error) Error() string { return e.Text }

// Unwrap gives the cause of the context that ended the wait, if one did.
func (e *Error) Unwrap() error { return e.cause }

// WantsSignIn says that the server knows nobody by what it was sent.
func (e *Error) WantsSignIn() bool { return e.Status == http.StatusUnauthorized }

// Unreachable begins the text of an Error when nobody answers at the address.
const Unreachable = "it can't be reached: "

var (
	errClosed = errors.New("the connection was closed")
	errLost   = errors.New("the server has forgotten the connection")
)

// Codes that the SDK gives to errors of its own. No server has said those.
const (
	codeClosing  = -32004
	codeRejected = -32005
)

// said gives the error that the server itself has answered with, or nil.
func said(err error) *jsonrpc.Error {
	answer, ok := errors.AsType[*jsonrpc.Error](err)
	if !ok || answer.Code == codeClosing || answer.Code == codeRejected {
		return nil
	}
	return answer
}

// delivery is what became of a request on its way to the server.
type delivery struct {
	over <-chan struct{} // closed when nobody waits any more

	mu        sync.Mutex
	sent      bool // a part of it may have reached the server
	status    int
	challenge []string
	body      string // what the server said with an error
	err       error  // of the way there
	refused   error  // why its answer is not taken
}

type deliveryKey struct{}

// isOver says whether nobody waits for the answer any more. The SDK tells the
// server so with another request that seems to be of the same delivery.
func (d *delivery) isOver() bool {
	select {
	case <-d.over:
		return true
	default:
		return false
	}
}

// note changes what is known of a delivery. There is none for most requests.
func (d *delivery) note(f func(d *delivery)) {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	f(d)
}

func (d *delivery) handedOver() { d.note(func(d *delivery) { d.sent = true }) }

// wrong puts in words why a request over HTTP failed.
func (d *delivery) wrong(err error) *Error {
	d.mu.Lock()
	defer d.mu.Unlock()
	e := &Error{Status: d.status, Challenge: d.challenge, NotRun: !d.sent}
	answer := said(err)
	e.answered = answer != nil || d.status > 0
	switch {
	case d.status >= http.StatusBadRequest:
		// Whoever sends another one may do so after the work is done, also a server
		// that answers 408 because it heard nothing for a while.
		e.NotRun = e.NotRun || d.status < http.StatusInternalServerError && d.status != http.StatusRequestTimeout
		e.Text = fmt.Sprintf("it answered with HTTP %d %s", d.status, http.StatusText(d.status))
		if d.status == http.StatusUnauthorized {
			e.Text = "it wants a sign-in (HTTP 401)"
		}
		e.Said = d.body
		if answer != nil {
			e.Said = answer.Message
		}
		if e.Said != "" {
			e.Text += ": " + e.Said
		}
	case answer != nil:
		e.Text = answer.Message
	case d.refused != nil:
		e.Text = d.refused.Error()
	case d.err != nil && d.sent:
		e.Text = "the connection broke off: " + onItsOwn(d.err)
	case d.err != nil:
		e.Text = Unreachable + onItsOwn(d.err)
	default:
		e.Text = onItsOwn(err)
	}
	return e
}

// onItsOwn is the text of an error without the address that Go puts before it,
// which may have a key in it.
func onItsOwn(err error) string {
	if e, ok := errors.AsType[*url.Error](err); ok {
		err = e.Err
	}
	return err.Error()
}

// UndoneError is an error of what Config.Wrap has put around the requests. It says
// that the server has refused this one, so nothing was done.
type UndoneError struct{ Err error }

func (e *UndoneError) Error() string { return e.Err.Error() }

// Unwrap gives the reason.
func (e *UndoneError) Unwrap() error { return e.Err }

// tail keeps the end of what a process writes.
type tail struct {
	mu   sync.Mutex
	kept []byte
	cut  bool // its first line has lost its start
}

const (
	maxTail  = 8 << 10
	maxWords = 400
)

func (t *tail) add(p []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(p) > maxTail {
		p, t.cut = p[len(p)-maxTail:], true
	}
	t.kept = append(t.kept, p...)
	if more := len(t.kept) - maxTail; more > 0 {
		t.kept, t.cut = slices.Delete(t.kept, 0, more), true
	}
}

var escapes = regexp.MustCompile("\x1b\\[[0-9:;<=>?]*[a-zA-Z]")

// words is the end of it in one line. The places in the code that an error came
// through say nothing to whoever only uses the server.
func (t *tail) words(clean blank) string {
	t.mu.Lock()
	text, cut := string(t.kept), t.cut
	t.mu.Unlock()
	if cut { // the start may be the end of a secret
		_, rest, found := strings.Cut(text, "\n")
		if !found {
			rest = text[len(text)/2:]
		}
		text = rest
	}
	// Before anything is cut, or a part of a secret would be left.
	text = escapes.ReplaceAllString(clean.Replace(text), "")
	var words []string
	for line := range strings.Lines(strings.ToValidUTF8(text, "\uFFFD")) {
		line = strings.Join(strings.Fields(line), " ")
		if line != "" && !strings.HasPrefix(line, "at ") {
			words = append(words, line)
		}
	}
	text = strings.Join(words, " ")
	if len(text) > maxWords {
		text = "..." + strings.ToValidUTF8(text[len(text)-maxWords:], "")
	}
	return text
}
