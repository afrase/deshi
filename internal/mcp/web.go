package mcp

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Headers of the protocol.
const (
	sessionHeader = "Mcp-Session-Id"
	methodHeader  = "Mcp-Method"
	eventHeader   = "Last-Event-ID"
)

const eventStream = "text/event-stream"

const (
	maxRedirects = 10
	maxFailure   = 4 << 10 // of what a server says with an error
)

var errTooMuch = fmt.Errorf("it sent more than %d MiB", maxMessage>>20)

func deliveryOf(ctx context.Context) *delivery {
	d, _ := ctx.Value(deliveryKey{}).(*delivery)
	return d
}

// web is a server that is reached over HTTP. It is also the outermost part of
// what carries a request there: it adds the server's headers, and keeps what
// comes back within limits.
type web struct {
	address string
	headers http.Header
	next    http.RoundTripper // with what the caller has put around it
	base    *http.Transport
	clean   blank
	sieve   *sieve

	mu      sync.Mutex
	replies map[jsonrpc.ID]context.CancelFunc // nil after leave
	// missed is called when a notice of the server may have been lost.
	missed func()
	// lost is called when the server knows the session no more.
	lost func()
}

func newWeb(config Config, clean blank, sieve *sieve) (*web, error) {
	u, err := url.Parse(config.URL)
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("its address is not one of the kind https://host/path")
	}
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	w := &web{address: config.URL, headers: http.Header{}, clean: clean, sieve: sieve, base: &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		DialContext:         dialer.DialContext,
		ForceAttemptHTTP2:   true,
		TLSHandshakeTimeout: 10 * time.Second,
		IdleConnTimeout:     90 * time.Second,
		// Or each of many answers to the server would need a connection of its own.
		MaxIdleConnsPerHost: maxAsked,
	}}
	w.replies = make(map[jsonrpc.ID]context.CancelFunc)
	w.headers.Set("User-Agent", config.Client)
	for name, value := range config.Headers {
		w.headers.Set(name, value)
	}
	w.next = wire{w.base}
	if config.Wrap != nil {
		w.next = config.Wrap(w.next)
	}
	return w, nil
}

func (w *web) begin() sdk.Transport {
	return &sdk.StreamableClientTransport{
		Endpoint:   w.address,
		HTTPClient: &http.Client{Transport: w, CheckRedirect: stay},
	}
}

// leave calls off the answers to the server's own requests, for which the SDK
// would wait without an end.
func (w *web) leave() {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, cancel := range w.replies {
		cancel()
	}
	w.replies = nil
}

func (w *web) end(session io.Closer) {
	w.leave()
	if session != nil {
		_ = session.Close()
	}
	w.base.CloseIdleConnections()
}

func (w *web) wrong(d *delivery, err error) *Error { return d.wrong(err) }

func (*web) words() string { return "" }

// stay follows a redirect only to the same server and with the same method. A
// request has the user's keys in its headers and may have anything in its body.
func stay(req *http.Request, via []*http.Request) error {
	req.Header.Del("Referer") // it may have a key in it, and a log would show it
	first := via[0]
	err := error(nil)
	switch {
	case len(via) >= maxRedirects:
		err = errors.New("it redirects without an end")
	case req.URL.Hostname() != first.URL.Hostname() || port(req.URL) != port(first.URL) && !upgrades(first.URL, req.URL),
		first.URL.Scheme == "https" && req.URL.Scheme != "https":
		// Only where it leads, not its path or query: they may have a key in them.
		err = fmt.Errorf("it redirects to another server, %s://%s, which is not followed", req.URL.Scheme, req.URL.Host)
	case req.Method != first.Method:
		err = errors.New("it redirects to a page, as if for a sign-in, and that can't be followed with a message")
	}
	if err != nil {
		deliveryOf(req.Context()).note(func(d *delivery) { d.refused = err })
	}
	return err
}

func upgrades(from, to *url.URL) bool {
	return from.Scheme == "http" && port(from) == "80" && to.Scheme == "https" && port(to) == "443"
}

func port(u *url.URL) string {
	switch {
	case u.Port() != "":
		return u.Port()
	case u.Scheme == "https":
		return "443"
	default:
		return "80"
	}
}

// RoundTrip carries the SDK's requests.
func (w *web) RoundTrip(req *http.Request) (resp *http.Response, err error) {
	defer func() {
		if p := recover(); p != nil { // in the caller's code, most likely
			resp, err = nil, errors.New("an internal error")
		}
	}()
	if id, ok := replyTo(req); ok {
		defer w.sieve.answered(id)
		return w.reply(req, id)
	}
	d := deliveryOf(req.Context())
	req = req.Clone(req.Context())
	maps.Copy(req.Header, w.headers)
	if req.Method == http.MethodGet && req.Header.Get(eventHeader) == "" || req.Header.Get(methodHeader) == "subscriptions/listen" {
		return w.hear(req), nil
	}
	resp, err = w.next.RoundTrip(req)
	if undone, ok := errors.AsType[*UndoneError](err); ok {
		d.note(func(d *delivery) { d.sent, d.status, d.challenge, d.refused = false, 0, nil, undone.Err })
	}
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= http.StatusBadRequest && req.Method == http.MethodPost {
		w.failed(d, resp)
		// A server says 404 of a session that it has ended. Many say 400 of one that
		// they forgot when they were started anew.
		if req.Header.Get(sessionHeader) != "" && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusBadRequest) {
			w.lost()
		}
	}
	if err := noServer(req, resp); err != nil {
		d.note(func(d *delivery) { d.refused = err })
	}
	if streams(resp) {
		resp.Body = &strained{Closer: resp.Body, from: bufio.NewReader(resp.Body), sieve: w.sieve, over: d}
	} else {
		resp.Body = &limited{ReadCloser: resp.Body, left: maxMessage, over: d}
	}
	return resp, nil
}

// replyTo says whether a request brings the server an answer, and to which of its
// own requests.
func replyTo(req *http.Request) (jsonrpc.ID, bool) {
	if req.Method != http.MethodPost || req.GetBody == nil {
		return jsonrpc.ID{}, false
	}
	body, err := req.GetBody()
	if err != nil {
		return jsonrpc.ID{}, false
	}
	defer func() { _ = body.Close() }()
	data, _ := io.ReadAll(body) // it is in the memory
	m, _ := jsonrpc.DecodeMessage(data)
	r, ok := m.(*jsonrpc.Response)
	if !ok {
		return jsonrpc.ID{}, false
	}
	return r.ID, true
}

// reply sends such an answer. The SDK sends it with a context that is never done,
// and closes no connection before it has arrived. So this one has a limit, and
// ends with the connection. What becomes of it is no news of the request during
// which the server has asked.
func (w *web) reply(req *http.Request, id jsonrpc.ID) (*http.Response, error) {
	ctx := context.WithValue(req.Context(), deliveryKey{}, (*delivery)(nil))
	ctx, cancel := context.WithTimeout(ctx, replyLimit)
	defer cancel()
	req = req.Clone(ctx)
	w.mu.Lock()
	if w.replies == nil {
		w.mu.Unlock()
		return nil, errClosed
	}
	w.replies[id] = cancel // the sieve admits each id once until answered
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		delete(w.replies, id)
		w.mu.Unlock()
	}()
	maps.Copy(req.Header, w.headers)
	resp, err := w.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	said, _ := io.ReadAll(io.LimitReader(resp.Body, maxFailure)) // it says nothing but why it is refused
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(said))
	return resp, nil
}

// failed notes what the server says with an error, if it is meant to be read
// by itself. The SDK gets it too.
func (w *web) failed(d *delivery, resp *http.Response) {
	if d == nil {
		return
	}
	start, _ := io.ReadAll(io.LimitReader(resp.Body, maxFailure))
	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(start), resp.Body), resp.Body}
	text := ""
	switch mediaType(resp) {
	case "application/json":
		text = messageIn(start)
	case "text/plain":
		text = string(start)
	}
	text = strings.Join(strings.Fields(strings.ToValidUTF8(w.clean.Replace(text), "\uFFFD")), " ")
	if len(text) > maxWords {
		text = strings.ToValidUTF8(text[:maxWords], "") + "..."
	}
	d.note(func(d *delivery) { d.body = text })
}

// messageIn finds the words in the JSON of an error. Those of the protocol may
// be about no request in particular, and the SDK drops them then.
func messageIn(body []byte) string {
	var said struct {
		Error       any
		Message     string
		Description string `json:"error_description"`
	}
	if json.Unmarshal(body, &said) != nil {
		return ""
	}
	if e, ok := said.Error.(map[string]any); ok {
		said.Error = e["message"]
	}
	text, _ := said.Error.(string)
	return cmp.Or(said.Description, said.Message, text)
}

func mediaType(resp *http.Response) string {
	kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	return kind
}

// streams says whether an answer is a stream of events. The SDK limits the size
// of each itself, but reads everything else whole.
func streams(resp *http.Response) bool {
	return resp.StatusCode >= 200 && resp.StatusCode < 300 && mediaType(resp) == eventStream
}

// noServer says of an answer that no MCP server gives why the SDK won't take it.
func noServer(req *http.Request, resp *http.Response) error {
	if req.Method != http.MethodPost || resp.StatusCode != http.StatusOK {
		return nil
	}
	switch mediaType(resp) {
	case eventStream, "application/json":
		return nil
	case "text/html":
		return errors.New("it answered with a web page and not as an MCP server: check the address")
	default:
		return errors.New("it did not answer as an MCP server: check the address")
	}
}

// limited is a body that fails after so many bytes.
type limited struct {
	io.ReadCloser

	left int64
	over *delivery
}

func (l *limited) Read(p []byte) (int, error) {
	if l.left <= 0 {
		l.over.note(func(d *delivery) { d.refused = errTooMuch })
		return 0, errTooMuch
	}
	n, err := l.ReadCloser.Read(p[:min(int64(len(p)), l.left)])
	l.left -= int64(n)
	return n, err
}

// wire is the innermost part. It notes how far a request got, whatever the
// caller's part around it does with it.
type wire struct{ base http.RoundTripper }

func (w wire) RoundTrip(req *http.Request) (*http.Response, error) {
	d := deliveryOf(req.Context())
	if d == nil || req.Method != http.MethodPost || d.isOver() {
		return w.base.RoundTrip(req)
	}
	// Nothing was sent as long as there is no connection. After that nobody knows.
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { d.handedOver() },
	}))
	resp, err := w.base.RoundTrip(req)
	d.note(func(d *delivery) {
		d.err, d.status, d.challenge, d.body = err, 0, nil, ""
		if resp != nil {
			d.status, d.challenge = resp.StatusCode, resp.Header.Values("WWW-Authenticate")
		}
	})
	return resp, err
}
