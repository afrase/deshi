package chatgpt

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/afrase/deshi/internal/api"
)

const (
	maxFailure = 64 << 10
	maxList    = 8 << 20
	maxReply   = 65 << 20 // whoever reads it takes less
)

// Client gives what makes the requests of a connection. It takes those of the
// Responses API and for the list of models. For all else it answers itself that there
// is no such place, so that nobody goes looking there with the token.
func (s *Service) Client(connection string, use *http.Client) *http.Client {
	client := *use
	next := use.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	client.Transport = &plan{s.account(connection), next}
	return &client
}

type plan struct {
	account *account
	next    http.RoundTripper
}

// RoundTrip gives an *api.Error for what only a person can mend.
func (p *plan) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		var err error
		body, err = io.ReadAll(req.Body)
		_ = req.Body.Close() // it was only read from
		if err != nil {
			return nil, err
		}
	}
	switch at := (&url.URL{Scheme: req.URL.Scheme, Host: req.URL.Host, Path: req.URL.Path}).String(); {
	case !strings.HasPrefix(at, Address+"/"):
		return nil, &api.Error{Kind: api.NotAllowed, Message: "a ChatGPT sign-in is only good for " + Address}
	case req.Method == http.MethodGet && at == Address+"/models" && req.Header.Get("Anthropic-Version") == "":
		return p.list(req)
	case req.Method == http.MethodPost && at == Address+"/responses":
		shaped, err := shape(body)
		if err != nil {
			return nil, &api.Error{Kind: api.Refused, Message: "the request can't be put into the form for a ChatGPT plan: " + err.Error()}
		}
		resp, err := p.send(req, shaped)
		if err == nil {
			resp.Body = &events{
				from: resp.Body, lines: bufio.NewReader(io.LimitReader(resp.Body, maxReply)),
				secrets: p.account.service.Secrets(p.account.name),
			}
		}
		return resp, err
	default:
		return with(&http.Response{StatusCode: http.StatusNotFound, Header: http.Header{}, Request: req}, []byte(`{"error":{"message":"a ChatGPT plan has nothing there"}}`)), nil
	}
}

// with gives a response another body.
func with(resp *http.Response, body []byte) *http.Response {
	resp.Body, resp.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	resp.Header.Del("Content-Length")
	return resp
}

// send sends a request with a token, and once more with a new one if that is refused.
// That is allowed, since a 401 says that nothing was done.
func (p *plan) send(req *http.Request, body []byte) (*http.Response, error) {
	token, err := p.account.token(req.Context(), "")
	for again := false; err == nil; again = true {
		try := req.Clone(req.Context())
		try.Header.Set("Authorization", "Bearer "+token)
		try.Body, try.ContentLength = http.NoBody, int64(len(body))
		if body != nil {
			try.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
			try.Body, _ = try.GetBody() // it gives no error
		}
		resp, failed := p.next.RoundTrip(try)
		if failed != nil {
			return nil, failed
		}
		if resp.StatusCode < http.StatusBadRequest {
			return resp, nil
		}
		if resp.StatusCode != http.StatusUnauthorized || again {
			return refused(resp, token)
		}
		_, _ = io.CopyN(io.Discard, resp.Body, 4<<10) // so that the connection can be used again
		_ = resp.Body.Close()
		token, err = p.account.token(req.Context(), token)
	}
	return nil, err
}

// limitReached is the code for a limit that is reached. OpenAI says that it may be one
// of the plan or of this program, so nobody may take the whole plan for used up.
const limitReached = "subscription_sharing_usage_limit_exceeded"

// known are the errors that only a plan has. words are for the user, "" if OpenAI's own
// will do. typ is how the same is called inside a reply.
var known = map[string]struct {
	kind       api.Kind
	typ, words string
}{
	limitReached: {api.NoMoney, "billing_error", "ChatGPT reported a usage limit for Deshi"},
	"subscription_sharing_user_not_eligible": {
		api.NotAllowed, "permission_error", "ChatGPT doesn't let this account or its workspace use a plan here",
	},
	"subscription_sharing_usage_unavailable":      {api.Overloaded, "overloaded_error", ""},
	"subscription_sharing_user_unavailable":       {api.Overloaded, "overloaded_error", ""},
	"subscription_sharing_unsupported_capability": {api.Refused, "invalid_request_error", ""},
	"subscription_sharing_route_not_supported":    {api.NotAllowed, "permission_error", ""},
	"subscription_sharing_invalid_user": {
		api.KeyRefused, "authentication_error", "OpenAI doesn't take this ChatGPT sign-in any more: sign in again",
	},
	"chatpass_v2_scope_not_authorized":          {api.NotAllowed, "permission_error", notAllowed},
	"chatpass_v2_invalid_authorization_context": {api.NotAllowed, "permission_error", notAllowed},
}

const notAllowed = "this sign-in doesn't allow the use of your ChatGPT plan: sign in again and allow it"

// explained gives the words for the user for a known error, of which OpenAI says theirs.
func explained(code, theirs string, secrets ...string) string {
	theirs = line(theirs, secrets...)
	words := cmp.Or(known[code].words, theirs)
	if code != limitReached {
		return words
	}
	// Only OpenAI knows which limit it is. Hosts look for the link at the very end.
	if theirs = strings.TrimSuffix(theirs, "."); theirs != "" && theirs != code {
		words += ". OpenAI says: " + theirs
	}
	return words + ". See " + Usage
}

// refused gives an answer that is an error in the form that all servers have. OpenAI
// may refuse a plan before the API sees the request, and says it in another one.
func refused(resp *http.Response, token string) (*http.Response, error) {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxFailure)) // what came of it will do
	_ = resp.Body.Close()
	body = []byte(clean(string(body), token))
	var said struct {
		Error     struct{ Code, Param, Message string }
		RequestID string `json:"request_id"`
	}
	var early struct{ Detail json.RawMessage }
	_ = json.Unmarshal(body, &said) // what doesn't fit is not said
	_ = json.Unmarshal(body, &early)
	if k, ok := known[said.Error.Code]; ok {
		after, never := api.Again(resp.Header)
		return nil, &api.Error{ // cleaned again, as an escape in the JSON can hide a token
			Kind: k.kind, Status: resp.StatusCode, Code: said.Error.Code, Param: line(said.Error.Param, token),
			Message:    explained(said.Error.Code, said.Error.Message, token),
			RequestID:  line(cmp.Or(resp.Header.Get("X-Request-ID"), said.RequestID), token),
			RetryAfter: after, NoRetry: never,
		}
	}
	if len(early.Detail) == 0 || string(early.Detail) == "null" {
		return with(resp, body), nil
	}
	var words string
	if json.Unmarshal(early.Detail, &words) != nil {
		var form any // written anew it has no needless escapes, which could hide a token
		_ = json.Unmarshal(early.Detail, &form)
		anew, err := encode(form)
		if err != nil {
			return nil, err
		}
		words = string(anew)
	}
	if resp.StatusCode == http.StatusUnauthorized {
		words = "OpenAI doesn't take this ChatGPT sign-in: " + words
	}
	body, err := encode(map[string]any{"error": map[string]any{"message": line(words)}})
	if err != nil {
		return nil, err
	}
	return with(resp, body), nil
}

// events is the body of a reply. An error in it that only a plan has gets the words and
// the type that say what it is.
type events struct {
	from    io.ReadCloser
	lines   *bufio.Reader
	secrets []string // that OpenAI may repeat
	left    []byte
	err     error
}

func (e *events) Read(p []byte) (int, error) {
	for len(e.left) == 0 {
		if e.err != nil {
			return 0, e.err
		}
		var got []byte
		got, e.err = e.lines.ReadBytes('\n')
		e.left = explain(got, e.secrets...)
	}
	n := copy(p, e.left)
	e.left = e.left[n:]
	return n, nil
}

func (e *events) Close() error { return e.from.Close() }

// explain changes a line with such an error, and gives any other back.
func explain(text []byte, secrets ...string) []byte {
	data, ok := bytes.CutPrefix(text, []byte("data:"))
	if !ok || !bytes.Contains(data, []byte(`"subscription_sharing_`)) && !bytes.Contains(data, []byte(`"chatpass_`)) {
		return text
	}
	type said struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Param   string `json:"param,omitempty"`
		Type    string `json:"type"`
	}
	var event struct {
		said

		Error     said
		Response  struct{ Error said }
		RequestID string `json:"request_id"`
	}
	// A field of another type than expected is left empty. Else the code would be lost
	// with it, and the request would be sent again.
	_ = json.Unmarshal(data, &event)
	if event.Type != "error" && event.Type != "response.failed" {
		return text
	}
	for _, one := range []said{event.Error, event.Response.Error, event.said} {
		k, ok := known[one.Code]
		if !ok {
			continue
		}
		one.Type, one.Param = k.typ, line(one.Param, secrets...)
		one.Message = explained(one.Code, one.Message, secrets...)
		anew, err := encode(map[string]any{"type": "error", "error": one, "request_id": line(event.RequestID, secrets...)})
		if err != nil {
			return text
		}
		return fmt.Appendf(nil, "data: %s\n", anew)
	}
	return text
}
