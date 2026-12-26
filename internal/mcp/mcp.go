// Package mcp reaches the tool servers of the user: it connects to one, lists
// its tools, calls them and ends it. With signin, which is for those that want
// the user to sign in, it is the only package that knows the protocol's SDK. It
// knows nothing of chats and files of settings.
package mcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Limits. Those of a call are the caller's to keep: it ends the call's context.
// Changed by tests only.
var (
	startLimit = 60 * time.Second // a first start may download the server
	listLimit  = 60 * time.Second
	checkLimit = 10 * time.Second // for a server after a call that was given up
	replyLimit = 10 * time.Second // for a server to take an answer to what it asked
)

// The protocol has two eras: a connection begins with initialize in one, and
// with server/discover in the other. The older way comes first, against what
// the specification prefers: an old server may never answer the newer
// question, but a new one always refuses the older one.
var eras = []string{"2025-11-25", "2026-07-28"}

// Config says which server to reach and how. Either Command or URL is set.
type Config struct {
	Client  string // the name and the version that the server is told
	Version string

	Command string // a program on the PATH of Env, or a path
	Args    []string
	Dir     string   // where it runs, an absolute path
	Env     []string // its whole environment, as "NAME=value"

	URL     string
	Headers map[string]string // for each request
	// Wrap puts something around what carries the requests, as a sign-in that adds
	// a token and gets a new one after a 401. nil leaves it as it is. A request
	// that comes in has all its headers, and one may be sent a second time only
	// if the server answered the first one with a 401 or 403. An error after such
	// an answer is an *UndoneError.
	Wrap func(http.RoundTripper) http.RoundTripper

	// Secrets are values that no error may show, as those of the variables that
	// the user has set for the server. Hidden finds more by itself. What the server
	// says of itself has none of them either, unless one is only a setting or a word.
	Secrets []string
	// Clean takes such values out of a text too, those that come up later, as a
	// token that Wrap has got. nil if there are none. It may be called at any time.
	Clean func(string) string

	// Changed is called in a goroutine of its own when the server has other tools
	// than before; nil if nobody wants to know.
	Changed func()
	// Left is told once of each tool that is left out since there is a secret in its
	// name, which it gets without that; nil if nobody wants to know.
	Left func(tool string)
}

// server is a way to reach one.
type server interface {
	// begin gives the SDK what it needs for one connection.
	begin() sdk.Transport
	// wrong puts in words why a request has failed.
	wrong(d *delivery, err error) *Error
	// words are the last ones of a program, "" if there are none.
	words() string
	// leave has nobody wait for the server any more. It may be called again, and
	// end does it first.
	leave()
	// end closes the connection, which may be nil, and returns when nothing is
	// left of what was started.
	end(session io.Closer)
}

// Client is a connection to a server. Its methods may be called by many at a
// time.
type Client struct {
	config  Config
	clean   blank
	own     ownWords
	server  server
	session *sdk.ClientSession
	about   string

	ctx   context.Context //nolint:containedctx // it ends all that goes on when the connection is over
	over  context.CancelCauseFunc
	begun chan struct{} // closed when the start is over, well or not: session and about stay as they are then
	ended chan struct{} // closed when nothing of the server is left

	mu       sync.Mutex
	tools    []Tool
	left     map[string]bool // the names that Left was told
	stale    bool            // the server says that it has other tools
	asking   bool            // somebody is asking for them
	alive    map[string]func()
	calls    int
	checking chan struct{} // closed when it is known if the server still answers; nil if nobody asks
}

// errSlow ends a start that takes too long.
var errSlow = errors.New("too slow")

// Connect starts or reaches a server and asks for its tools. ctx is only for the
// start: Close ends the connection. The error is an *Error, and nothing is left
// of what was started then.
func Connect(ctx context.Context, config Config) (*Client, error) {
	clean := newBlank(config)
	c := &Client{config: config, clean: clean, own: newOwnWords(config), left: map[string]bool{}, begun: make(chan struct{}), ended: make(chan struct{}), alive: map[string]func(){}}
	c.ctx, c.over = context.WithCancelCause(context.Background()) //nolint:contextcheck // it outlives the call
	if err := c.reach(); err != nil {
		c.over(err)
		return nil, &Error{Text: clean.Replace(err.Error()), NotRun: true}
	}
	start, cancel := context.WithTimeoutCause(ctx, startLimit, errSlow)
	defer cancel()
	err := c.begin(start)
	close(c.begun)
	if err != nil {
		if errors.Is(context.Cause(start), errSlow) {
			err.Text = fmt.Sprintf("it did not answer within %.0f s", startLimit.Seconds())
			err.Status, err.Challenge = 0, nil
		} else if ctx.Err() != nil {
			err.Text, err.cause = "the start was called off", context.Cause(ctx)
		}
		err.NotRun = true
		c.Close()
		return nil, c.told(err)
	}
	c.guard(func() {
		_ = c.session.Wait()
		c.finish(errClosed)
	})
	return c, nil
}

func (c *Client) reach() error {
	sieve := &sieve{changed: c.noticed, progress: c.progress}
	if c.config.Command != "" {
		p, err := startProcess(c.config, c.clean, sieve)
		if err != nil {
			return err
		}
		c.server = p
		return nil
	}
	w, err := newWeb(c.config, c.clean, sieve)
	if err != nil {
		return err
	}
	w.missed = c.noticed
	w.lost = func() { c.finish(errLost) }
	c.server = w
	return nil
}

// begin connects in the way that the server knows.
func (c *Client) begin(ctx context.Context) *Error {
	ctx, cancel := c.during(ctx)
	defer cancel()
	// The SDK closes what it could not begin, and that waits for the server too.
	stop := context.AfterFunc(ctx, c.server.leave)
	defer stop()
	client := sdk.NewClient(&sdk.Implementation{Name: c.config.Client, Version: c.config.Version}, &sdk.ClientOptions{
		// None of what a server could ask of a client.
		Capabilities:   &sdk.ClientCapabilities{},
		MultiRoundTrip: &sdk.MultiRoundTripOptions{Disabled: true},
		// The sieve hears it first. Without this the SDK doesn't ask to be told.
		ToolListChangedHandler: func(context.Context, *sdk.ToolListChangedRequest) { c.noticed() },
	})
	client.AddSendingMiddleware(once)
	for i, version := range eras {
		d := &delivery{over: ctx.Done()}
		session, err := client.Connect(context.WithValue(ctx, deliveryKey{}, d), c.server.begin(), &sdk.ClientSessionOptions{ProtocolVersion: version})
		if err == nil {
			c.session = session
			break
		}
		wrong := c.server.wrong(d, err)
		// Only a server that has answered may know the other way.
		if i == len(eras)-1 || ctx.Err() != nil || said(err) == nil && wrong.Status != http.StatusBadRequest {
			return wrong
		}
	}
	if about := c.session.InitializeResult(); about != nil {
		c.about = strings.TrimSpace(c.own.told.Replace(about.Instructions))
	}
	tools, err := c.list(ctx)
	if err != nil {
		return err
	}
	c.tools = tools
	return nil
}

var scopes = regexp.MustCompile(`(?i)\bscope\s*=\s*"[^"]*"`)

// told completes an error for the user: with the last words of a program, and
// without secrets.
func (c *Client) told(e *Error) *Error {
	e.Text, e.Said = c.clean.Replace(e.Text), c.clean.Replace(e.Said)
	// Of a challenge only the scopes are for people. An address in it has to stay.
	challenge := slices.Clone(e.Challenge)
	for i, text := range challenge {
		challenge[i] = scopes.ReplaceAllStringFunc(text, c.own.names.Replace)
	}
	e.Challenge = challenge
	if words := c.server.words(); words != "" {
		e.Text += ". It last wrote: " + words
	}
	return e
}

// About is what the server says of itself and how to use it.
func (c *Client) About() string { return c.about }

// Done is closed when the connection is over, by Close or by itself. A call
// after that is not run, and a new Client is needed.
func (c *Client) Done() <-chan struct{} { return c.ctx.Done() }

// Close ends the connection, and a program with all that it has started. It
// returns when nothing is left of it, which takes a few seconds if the program
// doesn't end by itself. It may be called again.
func (c *Client) Close() {
	c.End()
	<-c.ended
}

// End is Close for those who don't wait for it.
func (c *Client) End() { c.finish(errClosed) }

// Ended is closed when nothing is left of the connection.
func (c *Client) Ended() <-chan struct{} { return c.ended }

// finish begins to end the connection. Only the first call does anything.
func (c *Client) finish(why error) {
	c.mu.Lock()
	first := c.ctx.Err() == nil
	c.over(why)
	c.mu.Unlock()
	if !first {
		return
	}
	go func() {
		defer close(c.ended)
		defer func() { _ = recover() }()
		<-c.begun
		if c.session == nil { // and not an interface that holds nothing
			c.server.end(nil)
			return
		}
		c.server.end(c.session)
	}()
}

// guard runs f in a goroutine of its own, and a panic there harms nobody else.
func (c *Client) guard(f func()) {
	go func() {
		defer func() { _ = recover() }()
		f()
	}()
}

// soon ends a context whose answer has come. The stream that brought it has its
// end a moment later, and only a stream that is read to its end leaves the
// connection to the next request.
func soon(cancel context.CancelFunc) { time.AfterFunc(2*time.Second, cancel) }

// during gives a context that ends with ctx and with the connection.
func (c *Client) during(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(ctx)
	stop := context.AfterFunc(c.ctx, func() { cancel(context.Cause(c.ctx)) })
	return ctx, func() {
		stop()
		cancel(nil)
	}
}
