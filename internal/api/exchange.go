package api

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/afrase/deshi/internal/connect"
)

const (
	defaultSilence = 5 * time.Minute
	maxReply       = 64 << 20
	maxFailure     = 64 << 10 // of the body of an error
)

// errSilent cancels a request that got no byte for too long.
var errSilent = errors.New("silent")

// exchange is a request that was answered, its body still to be read.
type exchange struct {
	conn    *Connection
	address string        // for an error to name
	gaveUp  func() error  // the caller's reason to stop, or nil
	silent  func() string // what to say if the server was silent for too long, or ""
	end     context.CancelCauseFunc
	resp    *http.Response
	body    io.Reader
}

// readerFunc is an io.Reader.
type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// send sends a request and gives the answer if it is a good one.
func (c *Connection) send(
	ctx context.Context, method, path string, query url.Values, base http.Header, body []byte,
) (*exchange, error) {
	u, err := c.address(path, query)
	if err != nil {
		return nil, err
	}
	header, err := c.header(base)
	if err != nil {
		return nil, err
	}
	silence := c.Silence
	if silence <= 0 {
		silence = defaultSilence
	}
	x := &exchange{conn: c, address: shown(u), gaveUp: ctx.Err}
	ctx, x.end = context.WithCancelCause(ctx)
	timer := time.AfterFunc(silence, func() { x.end(errSilent) })
	x.silent = func() string {
		if !errors.Is(context.Cause(ctx), errSilent) {
			return ""
		}
		return fmt.Sprintf("the server sent nothing for %s", silence)
	}

	var connected atomic.Bool
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { connected.Store(true) },
	}), method, u.String(), http.NoBody)
	if err != nil {
		x.close()
		return nil, &Error{Kind: NotFound, Message: c.clean(x.address + " is not the address of a server")}
	}
	req.Header = header
	if body != nil {
		req.ContentLength = int64(len(body))
		req.GetBody = func() (io.ReadCloser, error) {
			from := bytes.NewReader(body)
			return io.NopCloser(readerFunc(func(p []byte) (int, error) {
				timer.Reset(silence) // a large chat on a slow line is not silent
				return from.Read(p)
			})), nil
		}
		req.Body, _ = req.GetBody() // it gives no error
	}
	client := *c.HTTP
	client.CheckRedirect = c.checkRedirect
	resp, err := client.Do(req) //nolint:bodyclose // close does it
	timer.Stop()
	if err != nil {
		kind := Unreachable
		if connected.Load() {
			kind = Broken
		}
		err = x.lost(err, kind)
		x.close()
		return nil, err
	}
	x.resp = resp
	// Only the wait for the server counts, not the time a caller takes.
	x.body = http.MaxBytesReader(nil, io.NopCloser(readerFunc(func(p []byte) (int, error) {
		timer.Reset(silence)
		defer timer.Stop()
		return resp.Body.Read(p)
	})), maxReply)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		defer x.close()
		return nil, x.refusal()
	}
	return x, nil
}

// checkRedirect follows a redirect only on the connection's own host, since
// the key goes along, and only if the request stays the same.
func (*Connection) checkRedirect(req *http.Request, via []*http.Request) error {
	first := via[0]
	secure := req.URL.Scheme == first.URL.Scheme || req.URL.Scheme == "https"
	if secure && strings.EqualFold(req.URL.Host, first.URL.Host) && req.Method == first.Method && len(via) < 5 {
		return nil
	}
	return &Error{
		Kind: NotFound, Status: req.Response.StatusCode,
		Message: fmt.Sprintf("%s sends the request on to %s, which is not this connection's address", shown(first.URL), shown(req.URL)),
	}
}

// lost says why there is no answer, or no more of it.
func (x *exchange) lost(err error, kind Kind) error {
	if stopped := x.gaveUp(); stopped != nil {
		return stopped
	}
	if words := x.silent(); words != "" {
		return x.identify(&Error{Kind: Broken, Message: words})
	}
	if e, ok := errors.AsType[*Error](err); ok { // a redirect
		e.Message = short(x.conn.clean(e.Message))
		return e
	}
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return x.identify(&Error{Kind: Broken, Message: "the reply is larger than 64 MiB", NoRetry: true})
	}
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		kind = Certificate
	}
	if e, ok := errors.AsType[*url.Error](err); ok {
		err = e.Err // its own words have the whole address
	}
	words := err.Error()
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		words = "the connection ended before the reply did"
	}
	return x.identify(&Error{Kind: kind, Message: short(x.conn.clean(words))})
}

// identify adds the id the server gave the request.
func (x *exchange) identify(err error) error {
	if e, ok := errors.AsType[*Error](err); ok && x.resp != nil && e.RequestID == "" {
		e.RequestID = short(x.conn.clean(requestID(x.resp.Header)))
	}
	return err
}

// refusal reads an answer that is an error. What came of it will do.
func (x *exchange) refusal() error {
	body, err := io.ReadAll(io.LimitReader(x.body, maxFailure))
	if stopped := x.gaveUp(); err != nil && stopped != nil {
		return stopped
	}
	e := x.conn.failure(x.resp.StatusCode, x.resp.Header, body)
	if e.Kind == NotFound {
		e.Message = short(x.conn.clean(x.address + ": " + e.Message))
	}
	return e
}

func (x *exchange) close() {
	x.end(nil)
	if x.resp != nil {
		_ = x.resp.Body.Close() // it was only read from
	}
}

// Get asks for a JSON object and puts it into v. One without the field
// needs is an error: a gateway may send its errors with status 200.
func (c *Connection) Get(ctx context.Context, path string, query url.Values, header http.Header, needs string, v any) error {
	x, err := c.send(ctx, http.MethodGet, path, query, header, nil)
	if err != nil {
		return err
	}
	defer x.close()
	body, err := io.ReadAll(x.body)
	if err != nil {
		return x.lost(err, Broken)
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil || fields[needs] == nil || string(fields[needs]) == "null" || json.Unmarshal(body, v) != nil {
		return c.failure(x.resp.StatusCode, x.resp.Header, body)
	}
	return nil
}

// Events are the events of a reply that is streamed.
type Events struct {
	x     *exchange
	lines *bufio.Reader
}

// Post sends a JSON body and gives the events of the answer. They have to
// be closed.
func (c *Connection) Post(ctx context.Context, path string, header http.Header, body []byte) (*Events, error) {
	header = header.Clone()
	header.Set("Content-Type", "application/json")
	x, err := c.send(ctx, http.MethodPost, path, nil, header, body)
	last := err
	for other := c.otherWay(c, last); other != nil; other = c.otherWay(other, last) {
		var again *exchange
		again, last = other.send(ctx, http.MethodPost, path, nil, header, body)
		if further(err, last) {
			x, err = again, last
		}
		if last == nil && c.Learned != nil {
			c.Learned(other.KeyForm, other.Root)
		}
	}
	if err != nil {
		return nil, err
	}
	// A gateway may answer 200 with an error, or with a page to sign in.
	switch kind, _, _ := mime.ParseMediaType(x.resp.Header.Get("Content-Type")); kind {
	case "application/json", "text/html":
		defer x.close()
		return nil, x.refusal()
	}
	return &Events{x, bufio.NewReader(x.body)}, nil
}

// aboutKey is how a server says with a 400 that it finds no key where it looks for
// one.
var aboutKey = regexp.MustCompile(`(?i)authoriz|authentic|api[ _-]?key`)

// further says whether a try in another way says more than the one before it. That
// the address isn't there does after a refused key: this key was taken.
func further(before, now error) bool {
	e, ok := errors.AsType[*Error](now)
	switch {
	case !ok:
		return true // it is the answer, or the caller gave up
	case e.Kind == NotFound:
		return kind(before) == KeyRefused
	default:
		return e.Kind != KeyRefused && !aboutKey.MatchString(e.Message)
	}
}

// otherWay gives the connection as it is to be tried after an error of the one that
// was tried last, or nil. A key can go in one of two headers, and the list of
// models may not have needed any. If there was no list, nobody has said where the
// paths begin either. Each is changed once.
func (c *Connection) otherWay(tried *Connection, err error) *Connection {
	other := *tried
	switch {
	case kind(err) == KeyRefused && c.Key != "" && tried.KeyForm == c.KeyForm:
		other.KeyForm = connect.KeyHeader
		if c.KeyForm == connect.KeyHeader {
			other.KeyForm = connect.KeyBearer
		}
	case kind(err) == NotFound && !c.RootKnown && tried.Root == c.Root:
		for _, root := range Roots(c.URL) {
			if root != c.Root {
				other.Root = root
			}
		}
	default:
		return nil
	}
	return &other
}

// kind gives the Kind of an *Error, "" for all else.
func kind(err error) Kind {
	if e, ok := errors.AsType[*Error](err); ok {
		return e.Kind
	}
	return ""
}

// Next gives the data of the next event. Any end is an error: a reply says
// itself when it is complete.
func (e *Events) Next() ([]byte, error) {
	var data []byte
	for {
		line, err := e.lines.ReadBytes('\n')
		if err != nil {
			return nil, e.x.lost(err, Broken)
		}
		line = bytes.TrimRight(line, "\r\n")
		if len(line) == 0 && len(data) > 0 {
			return data, nil
		}
		// The other fields aren't needed, and a line that begins with a
		// colon only keeps the connection open.
		if value, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			if len(data) > 0 {
				data = append(data, '\n')
			}
			data = append(data, bytes.TrimPrefix(value, []byte(" "))...)
		}
	}
}

// Failure makes the error of an event that says the reply failed.
func (e *Events) Failure(data []byte) error {
	return e.x.identify(e.x.conn.failure(0, nil, data))
}

// Broken makes the error of a stream that makes no sense.
func (e *Events) Broken(words string) error {
	return e.x.identify(&Error{Kind: Broken, Message: words})
}

// Close ends the request.
func (e *Events) Close() { e.x.close() }
