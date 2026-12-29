package mcp

import (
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
	"net/url"
	"strings"
	"sync"
	"time"
)

// Headers of the protocol.
const (
	versionHeader = "Mcp-Protocol-Version"
	sessionHeader = "Mcp-Session-Id"
	methodHeader  = "Mcp-Method"
	eventHeader   = "Last-Event-ID"
)

const eventStream = "text/event-stream"

const maxRedirects = 10

var errTooMuch = fmt.Errorf("it sent more than %d MiB", maxMessage>>20)

func deliveryOf(ctx context.Context) *delivery {
	d, _ := ctx.Value(deliveryKey{}).(*delivery)
	return d
}

// web reaches one MCP server. The session id is set by initialize alone.
type web struct {
	headers http.Header
	next    http.RoundTripper // with what the caller has put around it
	base    *http.Transport
	clean   blank
	sieve   *sieve

	mu      sync.Mutex
	address string
	session string
	version string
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

func (w *web) end() {
	defer w.base.CloseIdleConnections()
	if _, id := w.endpoint(); id == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if resp, err := w.open(ctx, http.MethodDelete, message{version: w.version}, ""); err == nil {
		_ = resp.Body.Close()
	}
}

func (w *web) endpoint() (address, id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.address, w.session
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

// RoundTrip is outside the caller's wrapper. Only the original request
// carries delivery state. Listening, replies and resumption do not.
func (w *web) RoundTrip(req *http.Request) (resp *http.Response, err error) {
	defer func() {
		if recover() != nil {
			resp, err = nil, errors.New("an internal error")
		}
	}()
	d := deliveryOf(req.Context())
	req = req.Clone(req.Context())
	maps.Copy(req.Header, w.headers)
	resp, err = w.next.RoundTrip(req)
	if undone, ok := errors.AsType[*UndoneError](err); ok {
		d.note(func(d *delivery) { d.sent, d.status, d.challenge, d.refused = false, 0, nil, undone.Err })
	}
	return resp, err
}

func (w *web) open(ctx context.Context, method string, m message, last string) (*http.Response, error) {
	var body io.Reader
	if method == http.MethodPost {
		data, err := json.Marshal(m)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(data)
	}
	address, id := w.endpoint()
	req, err := http.NewRequestWithContext(ctx, method, address, body)
	if err != nil {
		return nil, errors.New("its address can't be read")
	}
	if m.version != "" {
		req.Header.Set(versionHeader, m.version)
	}
	if id != "" && m.version != modern {
		req.Header.Set(sessionHeader, id)
	}
	if method == http.MethodPost {
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Content-Type", "application/json")
		if m.version == modern && m.Method != "" {
			req.Header.Set(methodHeader, m.Method)
			maps.Copy(req.Header, m.headers)
		}
	} else {
		req.Header.Set("Accept", eventStream)
		if last != "" {
			req.Header.Set(eventHeader, last)
		}
	}
	client := http.Client{Transport: w, CheckRedirect: stay}
	if method == http.MethodPost && m.Method == "tools/call" {
		// A redirect after the handshake could send a tool call twice.
		client.CheckRedirect = func(*http.Request, []*http.Request) error {
			return errors.New("the server tried to redirect a tool call")
		}
	}
	return client.Do(req)
}

func (w *web) send(ctx context.Context, m message) (message, error) {
	ctx, cancel := context.WithCancel(ctx)
	resp, err := w.open(ctx, http.MethodPost, m, "")
	if err != nil {
		cancel()
		return message{}, err
	}
	stream := streams(resp)
	if stream {
		defer soon(cancel) // let drain finish reading the stream
	} else {
		defer cancel()
	}
	if resp.StatusCode >= http.StatusBadRequest {
		// We have the status. A stalled error page must not hold the
		// call open or cancel the caller while we look for a reason.
		timer := time.AfterFunc(time.Second, cancel)
		defer timer.Stop()
		defer func() { _ = resp.Body.Close() }()
		err := w.failed(deliveryOf(ctx), resp, m)
		// A missing method isn't a lost session, even on HTTP 404.
		if a := said(err); a == nil || a.Code != methodNotFound {
			if _, id := w.endpoint(); id != "" && m.version != modern && m.call() && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusBadRequest) {
				w.lost()
			}
		}
		return message{}, err
	}
	if !m.call() {
		if m.Method == "notifications/initialized" {
			w.version = m.version
		}
		_ = resp.Body.Close()
		return message{}, nil
	}
	if err := w.sessionFrom(resp, m); err != nil {
		_ = resp.Body.Close()
		return message{}, err
	}
	if stream {
		return w.stream(ctx, resp.Body, m)
	}
	defer func() { _ = resp.Body.Close() }()
	if mediaType(resp) != "application/json" {
		if mediaType(resp) == "text/html" {
			return message{}, errors.New("it answered with a web page and not as an MCP server: check the address")
		}
		return message{}, errors.New("it did not answer as an MCP server: check the address")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxMessage+1))
	if err != nil {
		return message{}, err
	}
	if len(data) > maxMessage {
		return message{}, errTooMuch
	}
	for _, got := range decode(data) {
		if got.Method != "" {
			got.version = m.version
			w.sieve.handle(got, w)
		} else if bytes.Equal(got.ID, m.ID) {
			return got, nil
		}
	}
	return message{}, errors.New("the server gave no answer with the request's id")
}

func (w *web) sessionFrom(resp *http.Response, m message) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	// Follow a same-server redirect once, while finding the endpoint.
	if m.Method == "initialize" || m.Method == "server/discover" {
		if r := resp.Request; r != nil && r.Response != nil {
			w.address = r.URL.String()
		}
	}
	id := resp.Header.Get(sessionHeader)
	switch {
	case m.Method == "initialize":
		w.session = id
	case m.Method == "server/discover":
		w.session = ""
	case m.version != modern && w.session != "" && id != "" && id != w.session:
		return errors.New("the server answered for another session")
	}
	return nil
}

// A proxy may change or drop the content type of a JSON-RPC refusal.
// Read up to the usual message limit. Never show a partial body: it may
// end in the middle of a key, before we have a chance to redact it.
func failureBody(resp *http.Response, m message) (string, *rpcError) {
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMessage+1))
	if len(body) > maxMessage {
		body = nil
	}
	// A complete JSON object can precede a broken connection. Plain
	// text has no such end marker, so show it only after a clean EOF.
	if data := bytes.TrimSpace(body); len(data) > 0 && data[0] == '{' {
		if m.call() {
			if got, ok := parseMessage(data); ok && got.Error != nil && bytes.Equal(got.ID, m.ID) {
				return got.Error.Message, got.Error
			}
		}
		if text := messageIn(data); text != "" {
			return text, nil
		}
	}
	if err == nil && mediaType(resp) == "text/plain" {
		return string(body), nil
	}
	return "", nil
}

// Keep both the HTTP status and the server's reason. Redact before cutting
// the text so even a secret straddling the cut is removed.
func (w *web) failed(d *delivery, resp *http.Response, m message) error {
	text, answer := failureBody(resp, m)
	text = strings.Join(strings.Fields(strings.ToValidUTF8(w.clean.Replace(text), "\uFFFD")), " ")
	if len(text) > maxWords {
		text = strings.ToValidUTF8(text[:maxWords], "") + "..."
	}
	d.note(func(d *delivery) {
		d.body = text
		d.status = resp.StatusCode
		d.challenge = resp.Header.Values("WWW-Authenticate")
	})
	if answer != nil {
		answer.Message = text
		return answer
	}
	return fmt.Errorf("HTTP %d", resp.StatusCode)
}

// messageIn finds the words in the JSON of an error. It may have no request id.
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

func streams(resp *http.Response) bool {
	return resp.StatusCode >= 200 && resp.StatusCode < 300 && mediaType(resp) == eventStream
}
