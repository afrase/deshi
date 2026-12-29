// Package mcp reaches the tool servers of the user: it connects to one, lists
// its tools, calls them and ends it.
package mcp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// Limits. Those of a call are the caller's to keep: it ends the call's context.
// Changed by tests only.
var (
	startLimit = 60 * time.Second // a first start may download the server
	listLimit  = 60 * time.Second
	checkLimit = 10 * time.Second // for a server after a call that was given up
	replyLimit = 10 * time.Second // for a server to take an answer to what it asked
)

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
	// the user has set for the server. Hidden finds more by itself.
	Secrets []string
	// Clean takes such values out of a text too, those that come up later, as a
	// token that Wrap has got. nil if there are none. It may be called at any time.
	Clean func(string) string

	// Changed is called in a goroutine of its own when the server has other tools
	// than before; nil if nobody wants to know.
	Changed func()
}

// server is a way to reach one.
type server interface {
	// send waits for an answer only for a request with an id.
	send(context.Context, message) (message, error)
	// watch listens for changes until the connection ends.
	watch(context.Context, message)
	// wrong puts in words why a request has failed.
	wrong(d *delivery, err error) *Error
	// words are the last ones of a program, "" if there are none.
	words() string
	end()
}

// Client is a connection to a server. Its methods may be called by many at a
// time.
type Client struct {
	config  Config
	clean   blank
	own     blank // for what the server says of itself
	server  server
	version string
	next    atomic.Uint64
	about   string

	lifetime context.Context //nolint:containedctx // owned by the connection, independent of Connect and each call
	over     context.CancelCauseFunc
	begun    chan struct{} // closed when the start is over, well or not: version and about stay as they are then
	ended    chan struct{} // closed when nothing of the server is left

	mu       sync.Mutex
	tools    []Tool
	stale    bool // the server says that it has other tools
	asking   bool // somebody is asking for them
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
	c := &Client{config: config, clean: clean, own: newOwn(config), begun: make(chan struct{}), ended: make(chan struct{}), alive: map[string]func(){}}
	c.lifetime, c.over = context.WithCancelCause(context.Background()) //nolint:contextcheck // it outlives the call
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
	if p, ok := c.server.(*process); ok {
		c.guard(func() { <-p.silent; c.finish(errClosed) })
	}
	return c, nil
}

func (c *Client) reach() error {
	sieve := &sieve{changed: c.noticed, progress: c.progress, life: c.lifetime}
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

// told completes an error for the user: with the last words of a program, and
// without secrets.
func (c *Client) told(e *Error) *Error {
	e.Text, e.Said = c.clean.Replace(e.Text), c.clean.Replace(e.Said)
	if words := c.server.words(); words != "" {
		e.Text += ". It last wrote: " + words
	}
	return e
}

// About is what the server says of itself and how to use it.
func (c *Client) About() string { return c.about }

// Done is closed when the connection is over, by Close or by itself. A call
// after that is not run, and a new Client is needed.
func (c *Client) Done() <-chan struct{} { return c.lifetime.Done() }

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
	first := c.lifetime.Err() == nil
	c.over(why)
	c.mu.Unlock()
	if !first {
		return
	}
	go func() {
		defer close(c.ended)
		defer func() { _ = recover() }()
		<-c.begun
		c.server.end()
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
	stop := context.AfterFunc(c.lifetime, func() { cancel(c.why()) })
	if why := c.why(); why != nil { // AfterFunc runs in another goroutine
		cancel(why)
	}
	return ctx, func() {
		stop()
		cancel(nil)
	}
}
