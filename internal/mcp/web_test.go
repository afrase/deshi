package mcp

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/afrase/deshi/internal/mcp/mcptest"
)

// key is made up, and stands for one that nobody may see.
const key = "warm-bread-1234"

// front stands before the test's server and may answer in its place.
type front struct {
	next http.Handler
	mu   sync.Mutex
	seen []*http.Request
	do   func(w http.ResponseWriter, r *http.Request, body string) bool // true: it has answered
}

func (f *front) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(strings.NewReader(string(body)))
	f.mu.Lock()
	f.seen = append(f.seen, r)
	do := f.do
	f.mu.Unlock()
	if do == nil || !do(w, r, string(body)) {
		f.next.ServeHTTP(w, r)
	}
}

func (f *front) set(do func(w http.ResponseWriter, r *http.Request, body string) bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.do = do
}

// behind gives a server with something before it.
func behind(t *testing.T, script mcptest.Script) (Config, *visit, *front) {
	t.Helper()
	v := &visit{journal: mcptest.NewJournal(t), changed: make(chan struct{}, 100)}
	v.server = mcptest.NewServer(script, v.journal)
	f := &front{next: v.server}
	return Config{
		Client: "bakery", Version: "1", URL: serve(t, f) + "/mcp?token=" + key + "%2F1",
		Headers: map[string]string{"Authorization": "Bearer " + key + "/2", "X-Meadow": "north"},
		Changed: func() { v.changed <- struct{}{} },
	}, v, f
}

type carrier func(*http.Request) (*http.Response, error)

func (c carrier) RoundTrip(r *http.Request) (*http.Response, error) { return c(r) }

func TestHeaders(t *testing.T) {
	config, v, f := behind(t, mcptest.Script{Era: "old", Sessions: true})
	config.Wrap = func(next http.RoundTripper) http.RoundTripper {
		return carrier(func(r *http.Request) (*http.Response, error) {
			r = r.Clone(r.Context())
			r.Header.Set("X-Token", r.Header.Get("X-Meadow")+" gate")
			return next.RoundTrip(r)
		})
	}
	open(t, config, v)
	v.journal.Wait(t, "listening", 1)
	v.call(t, "echo", "{}")
	v.Close()
	f.mu.Lock()
	defer f.mu.Unlock()
	methods := map[string]int{}
	for _, r := range f.seen {
		methods[r.Method]++
		if r.Header.Get("Authorization") != "Bearer "+key+"/2" || r.Header.Get("X-Token") != "north gate" || r.Header.Get("User-Agent") != "bakery" {
			t.Errorf("%s has %v", r.Method, r.Header)
		}
	}
	if methods["POST"] != 4 || methods["GET"] != 1 || methods["DELETE"] != 1 {
		t.Errorf("requests: %v", methods)
	}
}

func TestSessionThatIsGone(t *testing.T) {
	for _, forgetful := range []bool{false, true} {
		v := connect(t, events, mcptest.Script{Era: "old", Sessions: true, Forgetful: forgetful})
		v.server.Forget()
		if e := v.fails(t.Context(), t, "echo"); !e.NotRun || e.Said != "no such session" || !strings.HasSuffix(e.Text, "can be made again over a new one") {
			t.Errorf("the call: %+v", e)
		}
		wait(t, v.Done(), "the end")
		if n := v.journal.Count("call echo"); n != 0 {
			t.Errorf("it came %d times", n)
		}
	}
}

func TestNewsAfterABreak(t *testing.T) {
	for _, era := range []string{"old", "new"} {
		v := connect(t, events, mcptest.Script{Era: era})
		// The connection stays usable through repeated breaks.
		for i := range 8 {
			v.journal.Wait(t, "listening", i+1)
			v.server.Break()
		}
		v.journal.Wait(t, "listening", 9)
		v.server.Change()
		wait(t, v.changed, "the news")
		v.call(t, "echo", "{}")
	}
}

// endless gives empty lines of an event, and counts what is read of them.
type endless struct{ read int }

func (e *endless) Read(p []byte) (int, error) {
	if e.read > maxMessage {
		return 0, io.EOF
	}
	n := copy(p, strings.Repeat("data:\n", len(p)/6+1))
	n -= n % 6
	e.read += n
	return n, nil
}

func TestEventWithoutEnd(t *testing.T) {
	var body endless
	if _, err := (&hearer{}).read(&body, &web{}, message{}); !errors.Is(err, errTooLong) || body.read > maxMessage/2 {
		t.Errorf("%d bytes of empty lines were kept: %v", body.read, err)
	}
}

func isCall(body string) bool { return strings.Contains(body, `"tools/call"`) }

func TestAnswersThatAreErrors(t *testing.T) {
	for _, era := range []string{"old", "new"} {
		for status, notRun := range map[int]bool{400: true, 403: true, 422: true, 429: true, 408: false, 500: false, 502: false, 504: false} {
			t.Run(fmt.Sprint(era, " ", status), func(t *testing.T) {
				config, v, f := behind(t, mcptest.Script{Era: era})
				open(t, config, v)
				asked := 0
				f.set(func(w http.ResponseWriter, _ *http.Request, body string) bool {
					if !isCall(body) {
						return false
					}
					asked++
					http.Error(w, "no "+key+"/2 today", status)
					return true
				})
				e := v.fails(t.Context(), t, "echo")
				want := fmt.Sprintf("it answered with HTTP %d %s: no *** today", status, http.StatusText(status))
				if e.NotRun != notRun || e.Status != status || e.Text != want {
					t.Errorf("failed: %+v", e)
				}
				if asked != 1 {
					t.Errorf("it was sent %d times", asked)
				}
			})
		}
	}
}

func TestSignInIsWanted(t *testing.T) {
	config, _, f := behind(t, mcptest.Script{})
	f.set(func(w http.ResponseWriter, _ *http.Request, _ string) bool {
		w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="https://bakery.test/meta"`)
		w.WriteHeader(http.StatusUnauthorized)
		return true
	})
	c, err := Connect(t.Context(), config)
	e := failure(t, c, err)
	if !e.WantsSignIn() || !e.NotRun || len(e.Challenge) != 1 || e.Text != "it wants a sign-in (HTTP 401)" {
		t.Errorf("failed: %+v", e)
	}
	if len(f.seen) != 1 {
		t.Errorf("it was asked %d times", len(f.seen))
	}
}

// The server asks something itself while the connection begins, and refuses the
// answer. That says nothing of the request that begins it. Even a 401
// for a ping response must not turn into a sign-in prompt.
func TestAnswerThatIsRefusedDuringTheStart(t *testing.T) {
	for status, want := range map[int]string{
		http.StatusServiceUnavailable: "the oven is cold",
		http.StatusUnauthorized:       "the oven is cold",
	} {
		config, _, f := behind(t, mcptest.Script{})
		refused := make(chan struct{}, 1)
		config.Wrap = func(next http.RoundTripper) http.RoundTripper {
			return carrier(func(r *http.Request) (*http.Response, error) {
				resp, err := next.RoundTrip(r)
				if err == nil && resp.StatusCode == status {
					refused <- struct{}{}
				}
				return resp, err
			})
		}
		f.set(func(w http.ResponseWriter, _ *http.Request, body string) bool {
			if !strings.Contains(body, `"method"`) {
				w.WriteHeader(status)
				return true
			}
			w.Header().Set("Content-Type", eventStream)
			_, _ = io.WriteString(w, "data: {\"jsonrpc\":\"2.0\",\"id\":\"rye\",\"method\":\"ping\"}\n\n")
			_ = http.NewResponseController(w).Flush()
			<-refused
			_, _ = fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"id\":%s,\"error\":{\"code\":-32000,\"message\":\"the oven is cold\"}}\n\n", idOf(body))
			return true
		})
		c, err := Connect(t.Context(), config)
		if e := failure(t, c, err); e.Status == status || !strings.HasSuffix(e.Text, want) {
			t.Errorf("%d: HTTP %d, %v", status, e.Status, e)
		}
	}
}

func TestRedirects(t *testing.T) {
	var strayed []*http.Request
	other := serve(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { strayed = append(strayed, r) }))
	config, v, f := behind(t, mcptest.Script{Era: "old"})
	f.set(func(w http.ResponseWriter, r *http.Request, _ string) bool {
		if r.URL.Path == "/mcp" {
			http.Redirect(w, r, "/mcp/", http.StatusTemporaryRedirect)
		}
		return r.URL.Path == "/mcp"
	})
	open(t, config, v)
	v.call(t, "echo", "{}")

	for status, target := range map[int]string{307: other + "/a?" + key, 302: "/login"} {
		f.set(func(w http.ResponseWriter, r *http.Request, _ string) bool {
			http.Redirect(w, r, target, status)
			return true
		})
		c, err := Connect(t.Context(), config)
		if e := failure(t, c, err); !strings.HasPrefix(e.Text, "it redirects to") || strings.Contains(e.Text, key) {
			t.Errorf("to %s: %s", target, e.Text)
		}
	}
	if len(strayed) > 0 {
		t.Errorf("the other server got %v", strayed[0].Header)
	}
}

func TestNobodyThere(t *testing.T) {
	config, v, f := behind(t, mcptest.Script{})
	s := httptest.NewServer(f)
	config.URL = s.URL + "/?token=" + key
	config.Headers = map[string]string{"Connection": "close"} // or the call may still find an old one
	open(t, config, v)
	s.CloseClientConnections()
	s.Close()
	e := v.fails(t.Context(), t, "echo")
	if !e.NotRun || !strings.HasPrefix(e.Text, "it can't be reached: dial tcp 127.0.0.1") || strings.Contains(e.Text, key) {
		t.Errorf("the call: %+v", e)
	}
	c, err := Connect(t.Context(), config)
	if e := failure(t, c, err); !e.NotRun || !strings.HasPrefix(e.Text, "it can't be reached: dial tcp") {
		t.Errorf("the start: %+v", e)
	}
	config.URL = "ftp://bakery.test"
	c, err = Connect(t.Context(), config)
	if e := failure(t, c, err); !e.NotRun || !strings.HasPrefix(e.Text, "its address is not") {
		t.Errorf("a wrong address: %+v", e)
	}
}

// An address of something else says so, in words for whoever typed it.
func TestNoServerThere(t *testing.T) {
	config, _, f := behind(t, mcptest.Script{})
	for kind, want := range map[string]string{
		"text/html; charset=utf-8": "it answered with a web page and not as an MCP server: check the address",
		"text/plain":               "it did not answer as an MCP server: check the address",
		"":                         "it did not answer as an MCP server: check the address",
	} {
		f.set(func(w http.ResponseWriter, _ *http.Request, _ string) bool {
			w.Header()["Content-Type"] = []string{kind}
			_, _ = w.Write([]byte("<html>Rye bread</html>"))
			return true
		})
		c, err := Connect(t.Context(), config)
		if e := failure(t, c, err); e.Text != want {
			t.Errorf("%q: %s", kind, e.Text)
		}
	}
}

func TestWrapThatFails(t *testing.T) {
	config, v, _ := behind(t, mcptest.Script{})
	var trouble func()
	config.Wrap = func(next http.RoundTripper) http.RoundTripper {
		return carrier(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodPost && trouble != nil {
				trouble()
				return nil, errors.New("no token for " + key + "/2")
			}
			return next.RoundTrip(r)
		})
	}
	open(t, config, v)
	trouble = func() {}
	if e := v.fails(t.Context(), t, "echo"); !e.NotRun || !strings.HasSuffix(e.Text, "no token for ***") {
		t.Errorf("without a token: %+v", e)
	}
	trouble = func() { panic("in the caller's code") }
	if e := v.fails(t.Context(), t, "echo"); !e.NotRun || !strings.HasSuffix(e.Text, "an internal error") {
		t.Errorf("a panic: %+v", e)
	}
}

// Who sends a request again must be able to say that the server did nothing, also
// after a first try that was answered. And what it knows is in no text.
func TestWrapThatSendsAgain(t *testing.T) {
	config, v, _ := behind(t, mcptest.Script{})
	const token = "crumb-1"
	config.Clean = func(text string) string { return strings.ReplaceAll(text, token, "***") }
	refuse := false
	config.Wrap = func(next http.RoundTripper) http.RoundTripper {
		return carrier(func(r *http.Request) (*http.Response, error) {
			resp, err := next.RoundTrip(r)
			if r.Method == http.MethodPost && refuse && err == nil {
				_ = resp.Body.Close()
				return nil, &UndoneError{Err: errors.New("no new one for " + token)}
			}
			return resp, err
		})
	}
	open(t, config, v)
	refuse = true
	if e := v.fails(t.Context(), t, "echo"); !e.NotRun || e.Status != 0 || !strings.HasSuffix(e.Text, "no new one for ***") {
		t.Errorf("got %+v", e)
	}
}

// Interrupt a tool call after its first event. A resume reads the rest
// with GET and the given id. Without such an id we cannot safely retry.
func TestCallIsNeverRepeated(t *testing.T) {
	for _, resume := range []bool{true, false} {
		config, v, f := behind(t, mcptest.Script{Era: "old", Sessions: true})
		open(t, config, v)
		v.journal.Wait(t, "listening", 1)
		var calls, gets atomic.Int32
		var id atomic.Value
		f.set(func(w http.ResponseWriter, r *http.Request, body string) bool {
			switch {
			case isCall(body):
				calls.Add(1)
				id.Store(idOf(body))
				w.Header().Set("Content-Type", eventStream)
				if resume {
					_, _ = io.WriteString(w, "id: 23\nretry: 1\ndata:\n\n")
				}
				_, _ = io.WriteString(w, ": interrupted\n\n")
				return true
			case r.Method == http.MethodGet && r.Header.Get(eventHeader) != "":
				gets.Add(1)
				if r.Header.Get(eventHeader) != "23" || r.Header.Get(sessionHeader) == "" {
					t.Errorf("resumed with headers %v", r.Header)
				}
				w.Header().Set("Content-Type", eventStream)
				_, _ = fmt.Fprintf(w, `data: {"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"done"}]}}`+"\n\n", id.Load())
				return true
			default:
				return false
			}
		})
		r, err := v.Call(t.Context(), "echo", nil, nil)
		if resume {
			if err != nil || r.Text != "done" || gets.Load() != 1 {
				t.Errorf("resumed %d times: %+v, %v", gets.Load(), r, err)
			}
		} else if e := failure(t, r, err); e.NotRun || gets.Load() != 0 {
			t.Errorf("resumed %d times: %+v", gets.Load(), e)
		}
		if calls.Load() != 1 {
			t.Errorf("the call went out %d times", calls.Load())
		}
		v.Close()
	}
}

func TestHeaderMismatch(t *testing.T) {
	config, v, f := behind(t, mcptest.Script{Era: "new"})
	var calls []string
	f.set(func(w http.ResponseWriter, r *http.Request, body string) bool {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(body, `"tools/list"`):
			schema := `{"type":"object"}`
			if len(calls) > 0 {
				schema = `{"type":"object","properties":{"text":{"type":"string","x-mcp-header":"Tone"}}}`
			}
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"resultType":"complete","tools":[{"name":"echo","inputSchema":%s}]}}`, idOf(body), schema)
			return true
		case isCall(body):
			calls = append(calls, r.Header.Get("Mcp-Param-Tone"))
			if len(calls) == 1 {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32020,"message":"header mismatch"}}`, idOf(body))
				return true
			}
		}
		return false
	})
	open(t, config, v)
	r, err := v.Call(t.Context(), "echo", []byte(`{"text":"soft"}`), nil)
	if e := failure(t, r, err); !e.NotRun || e.Text != errAgain.Error() {
		t.Errorf("the first call: %+v", e)
	}
	if r := v.call(t, "echo", `{"text":"soft"}`); r.Text != "soft" {
		t.Errorf("the next one: %+v", r)
	}
	if !slices.Equal(calls, []string{"", "soft"}) {
		t.Errorf("the calls had the headers %q", calls)
	}
}

func idOf(body string) string {
	_, rest, _ := strings.Cut(body, `"id":`)
	id, _, _ := strings.Cut(rest, ",")
	return id
}
