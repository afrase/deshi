package api

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/afrase/deshi/internal/connect"
)

// Connection is a server and how to talk to it. It doesn't change.
type Connection struct {
	URL       string // where the server is, as the user wrote it
	Root      string // what stands between that and an API's paths, one of Roots
	RootKnown bool   // the server has shown Root; if not, a 404 may be about it
	Key       string // "" for none
	// Secrets gives what else may not be in an error, for one whose HTTP brings a key of
	// its own; nil for nothing.
	Secrets func() []string
	KeyForm connect.KeyForm
	// Learned gets another KeyForm or Root that the server took instead. nil:
	// nobody wants to know.
	Learned func(connect.KeyForm, string)
	// Session is the id of the chat that the requests are of; "" for none.
	Session string
	// Title is what X-Title calls the app; "" for Deshi. Headers win over it.
	Title string
	// Headers are added to each request. ${NAME} stands for a variable of
	// Env, and an empty value removes a header. ${DESHI_SESSION} is Session,
	// whatever Env says, and a header with it is left out if there is none.
	Headers map[string]string
	Env     []string        // "NAME=value", as os.Environ gives it
	Extra   json.RawMessage // for Merge into each request's body
	// Reasoning is where Chat Completions sends the model's own back; "" is where it
	// came from, and "none" nowhere.
	Reasoning string
	Silence   time.Duration // no byte for this long is a break; 0: 5 minutes
	HTTP      *http.Client  // must be set; only its handling of redirects isn't used
}

// NewClient makes an HTTP client that shares nothing with the default one.
// It has no time limit for a whole reply, which may take an hour.
func NewClient() *http.Client {
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	return &http.Client{Transport: &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		DialContext:         dialer.DialContext,
		ForceAttemptHTTP2:   true,
		TLSHandshakeTimeout: 10 * time.Second,
		IdleConnTimeout:     90 * time.Second,
		MaxIdleConnsPerHost: 8,
	}}
}

// version is how an address ends if the user wrote the version of the API too. One
// further in front may be anything, as the version of a gateway.
var version = regexp.MustCompile(`/v\d+[a-z0-9]*$`)

// Roots gives what may stand between an address and an API's paths, the most
// likely first. The two families of APIs are documented differently: for one the
// address has the version in it, for the other it hasn't.
func Roots(address string) []string {
	if version.MatchString(strings.TrimRight(address, "/")) {
		return []string{"", "/v1"}
	}
	return []string{"/v1", ""}
}

// address gives the full address of path, with query added.
func (c *Connection) address(path string, query url.Values) (*url.URL, error) {
	u, err := url.Parse(c.URL)
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return nil, &Error{Kind: NotFound, Message: c.clean(fmt.Sprintf("%q is not the address of a server", c.URL))}
	}
	u = u.JoinPath(c.Root, path)
	if len(query) > 0 {
		all := u.Query()
		maps.Copy(all, query)
		u.RawQuery = all.Encode()
	}
	return u, nil
}

// shown is an address as an error may name it.
func shown(u *url.URL) string {
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path}).String()
}

// sessionVariable is no variable of the environment: commands don't get it, and
// it is no secret.
const sessionVariable = "DESHI_SESSION"

var variable = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// header puts the connection's own headers over those of the API.
func (c *Connection) header(base http.Header) (http.Header, error) {
	h := base.Clone()
	h.Set("User-Agent", "deshi")
	h.Set("X-Title", cmp.Or(c.Title, "Deshi"))
	// Compressed, a reply could sit in a buffer and look like silence.
	h.Set("Accept-Encoding", "identity")
	switch {
	case c.Key == "":
	case c.KeyForm == connect.KeyHeader:
		h.Set("X-Api-Key", c.Key)
	default:
		h.Set("Authorization", "Bearer "+c.Key)
	}
	// Gateways that keep records group requests by it. Others pass over it.
	if c.Session != "" {
		h.Set("X-Session-Id", c.Session)
	}
	for _, name := range slices.Sorted(maps.Keys(c.Headers)) {
		if c.leavesOut(c.Headers[name]) {
			continue
		}
		value, missing := c.expand(c.Headers[name])
		if missing != "" {
			return nil, &Error{Kind: NoKey, Message: "the variable " + missing + " is not set"}
		}
		if value == "" {
			h.Del(name)
		} else {
			h.Set(name, value)
		}
	}
	for name, values := range h {
		// net/http would refuse it too, but as if the network were at fault.
		if strings.ContainsFunc(values[0], unicode.IsControl) {
			return nil, &Error{Kind: NoKey, Message: "the header " + name + " has a line break or another control character in it"}
		}
	}
	return h, nil
}

// leavesOut says whether a header's value needs a chat and there is none.
func (c *Connection) leavesOut(value string) bool {
	return c.Session == "" && strings.Contains(value, "${"+sessionVariable+"}")
}

// expand fills in the variables, or names one that isn't set.
func (c *Connection) expand(value string) (full, missing string) {
	full = variable.ReplaceAllStringFunc(value, func(ref string) string {
		name := variable.FindStringSubmatch(ref)[1]
		v := c.lookup(name)
		if v == "" {
			missing = cmp.Or(missing, name)
		}
		return v
	})
	return full, missing
}

// lookup gives a variable's value. The last one counts, as for a command
// that gets the same list.
func (c *Connection) lookup(name string) string {
	if name == sessionVariable {
		return c.Session
	}
	for _, e := range slices.Backward(c.Env) {
		if value, ok := strings.CutPrefix(e, name+"="); ok {
			return value
		}
	}
	return ""
}

// credential is the name of a header that may hold a key written out.
var credential = regexp.MustCompile(`(?i)auth|key|token|secret|cookie`)

// clean takes every key out of a text that came from outside: a server or a
// proxy may repeat what it was sent.
func (c *Connection) clean(s string) string {
	secrets := []string{c.Key}
	if c.Secrets != nil {
		secrets = append(secrets, c.Secrets()...)
	}
	if u, err := url.Parse(c.URL); err == nil {
		password, _ := u.User.Password()
		secrets = append(secrets, password)
	}
	for name, value := range c.Headers {
		if c.leavesOut(value) {
			continue
		}
		for _, ref := range variable.FindAllStringSubmatch(value, -1) {
			secrets = append(secrets, c.lookup(ref[1]))
		}
		if credential.MatchString(name) {
			full, _ := c.expand(value)
			_, bare, _ := strings.Cut(full, " ") // without its "Bearer"
			for _, secret := range []string{full, bare} {
				if c.Session == "" {
					secrets = append(secrets, secret)
				} else { // what is written around the chat's id may be a key
					secrets = append(secrets, strings.Split(secret, c.Session)...)
				}
			}
		}
	}
	// Anything shorter is no secret, and a text without it makes no sense. The
	// chat's id is none either.
	secrets = slices.DeleteFunc(secrets, func(s string) bool { return len(s) < 4 || s == c.Session })
	// The longest first, since one may be a part of another.
	slices.SortFunc(secrets, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	for _, secret := range secrets {
		s = strings.ReplaceAll(s, secret, "[key]")
	}
	return s
}

// failure makes the Error for a server's answer. status is 0 and header nil
// for an error inside a reply.
func (c *Connection) failure(status int, header http.Header, body []byte) *Error {
	f := readFailure(body)
	after, never := Again(header)
	return &Error{
		Kind:       kindOf(status, f),
		Status:     status,
		Code:       short(c.clean(cmp.Or(f.code, f.typ))),
		Param:      short(c.clean(f.param)),
		Message:    short(c.clean(cmp.Or(f.message, http.StatusText(status)))),
		RequestID:  short(c.clean(cmp.Or(requestID(header), f.requestID))),
		RetryAfter: after,
		NoRetry:    never,
	}
}

// Again reads whether a server wants to be asked again, and when.
func Again(h http.Header) (after time.Duration, never bool) {
	return retryAfter(h), h.Get("X-Should-Retry") == "false"
}

func requestID(h http.Header) string {
	return cmp.Or(h.Get("Request-Id"), h.Get("X-Request-ID"))
}
