package signin

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
)

const (
	maxBody      = 1 << 20
	maxWords     = 300
	maxRedirects = 10
	patience     = 30 * time.Second // for one request
)

// agent makes the requests of a sign-in.
type agent struct {
	server *url.URL // the tool server
	auth   *url.URL // metadata address from the user, if any
	local  bool     // it is on this machine
	http   *http.Client
	clean  func(string) string // takes tokens out of a text
	hidden []string            // what no text may show either
}

// newAgent takes the client that makes the requests, whose transport is shared.
func newAgent(s Server, use *http.Client, clean func(string) string) (*agent, error) {
	u, err := url.Parse(s.URL)
	if err != nil || u.Host == "" {
		return nil, errors.New("its address can't be read")
	}
	a := &agent{server: u, local: isLoopback(u.Hostname()), clean: clean, hidden: slices.Clone(s.Secrets)}
	if err := a.safe(origin(u)); err != nil {
		return nil, fmt.Errorf("a sign-in is not possible over its address: %w", err)
	}
	if s.MetadataURL != "" {
		a.auth, _ = url.Parse(s.MetadataURL) // given checks it before use
	}
	next := use.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	a.http = &http.Client{Transport: &toOwn{next: next, server: u, headers: s.Headers}, CheckRedirect: a.follow, Timeout: patience}
	return a, nil
}

func isLoopback(host string) bool {
	ip, _ := netip.ParseAddr(host)
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return ip.IsLoopback() || host == "localhost" || strings.HasSuffix(host, ".localhost")
}

// Shared carrier addresses aren't public either, though IsPrivate excludes them.
var shared = netip.MustParsePrefix("100.64.0.0/10")

func nonPublic(host string) bool {
	ip, err := netip.ParseAddr(strings.TrimSuffix(host, "."))
	if err != nil {
		return false // a name, not an IP literal
	}
	ip = ip.Unmap()
	return !ip.IsGlobalUnicast() || ip.IsPrivate() || shared.Contains(ip)
}

func origin(u *url.URL) string { return u.Scheme + "://" + u.Host }

// A private server or issuer is allowed only at a configured origin. A
// challenge, metadata document or redirect cannot add another one.
func (a *agent) configured(u *url.URL) bool {
	return a.server != nil && sameOrigin(u, a.server) || a.auth != nil && sameOrigin(u, a.auth)
}

// safe refuses an address over which others could listen. And a server that is
// somewhere else has no business with what runs on this machine.
func (a *agent) safe(address string) error {
	u, err := url.Parse(address)
	switch {
	case err != nil || u.Host == "" || u.User != nil:
		return errors.New("it is not of the kind https://host/path")
	case isLoopback(u.Hostname()):
		if !a.local {
			return errors.New("it leads from the server to a program on this machine")
		}
		if u.Scheme == "http" || u.Scheme == "https" {
			return nil
		}
	case nonPublic(u.Hostname()) && !a.configured(u):
		return errors.New("it leads to a non-public address")
	case u.Scheme == "https":
		return nil
	}
	return errors.New("it has to begin with https://")
}

// follow lets only a request for metadata be redirected. The others have a code
// or a token in them.
func (a *agent) follow(req *http.Request, via []*http.Request) error {
	req.Header.Del("Referer") // the address before may have a key in it
	if via[0].Method != http.MethodGet {
		return http.ErrUseLastResponse
	}
	if len(via) >= maxRedirects {
		return errors.New("it redirects without an end")
	}
	return a.safe(req.URL.String())
}

// toOwn gives the user's headers to the server that they are for, and only there.
type toOwn struct {
	next    http.RoundTripper
	server  *url.URL
	headers map[string]string
}

func (t *toOwn) RoundTrip(req *http.Request) (*http.Response, error) {
	if len(t.headers) > 0 && sameOrigin(req.URL, t.server) {
		req = req.Clone(req.Context())
		for name, value := range t.headers {
			if req.Header.Get(name) == "" {
				req.Header.Set(name, value)
			}
		}
	}
	return t.next.RoundTrip(req)
}

func sameOrigin(a, b *url.URL) bool {
	return a.Scheme == b.Scheme && strings.EqualFold(a.Hostname(), b.Hostname()) && portOf(a) == portOf(b)
}

func portOf(u *url.URL) string {
	switch {
	case u.Port() != "":
		return u.Port()
	case u.Scheme == "https":
		return "443"
	default:
		return "80"
	}
}

// refusal is an answer that is an error.
type refusal struct {
	status int
	code   string // as OAuth has it, "" for none
	words  string
}

func (r *refusal) Error() string {
	text := fmt.Sprintf("it answered with HTTP %d", r.status)
	if r.words != "" {
		text += ": " + r.words
	}
	return text
}

var errNotJSON = errors.New("its answer is not what was asked for")

// ask sends a request and reads the answer into into, unless that is nil. An
// error has no address in it and nothing that was sent.
func (a *agent) ask(req *http.Request, into any) error {
	req.Header.Set("Accept", "application/json")
	resp, err := a.http.Do(req)
	if err != nil {
		if wrong, ok := errors.AsType[*url.Error](err); ok {
			err = wrong.Err
		}
		return fmt.Errorf("%s can't be reached: %w", req.URL.Host, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return fmt.Errorf("the connection to %s broke off: %w", req.URL.Host, err)
	}
	var said struct {
		Error       any
		Description any `json:"error_description"`
	}
	_ = json.Unmarshal(body, &said) // most pages of errors are no JSON
	code, _ := said.Error.(string)
	description, _ := said.Description.(string)
	if resp.StatusCode < 200 || resp.StatusCode > 299 || code != "" { // some say it with a 200
		return &refusal{status: resp.StatusCode, code: code, words: a.words(code, description)}
	}
	if into != nil && json.Unmarshal(body, into) != nil { // its own error would quote the answer
		return errNotJSON
	}
	return nil
}

// words puts together what a server says of an error, in one line without
// anything that belongs to a token.
func (a *agent) words(code, description string) string {
	text := code
	if description != "" && description != code {
		text = strings.TrimPrefix(code+": "+description, ": ")
	}
	for _, secret := range a.hidden {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "***")
		}
	}
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && !unicode.IsSpace(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(a.clean(text), ""))
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > maxWords {
		text = strings.ToValidUTF8(text[:maxWords], "") + "..."
	}
	return text
}
