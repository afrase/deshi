package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/afrase/deshi/internal/mcp/mcptest"
)

func TestModernRequests(t *testing.T) {
	const tools = `[{"name":"echo","inputSchema":{"type":"object","properties":{
		"text":{"type":"string","x-mcp-header":"Tone"},
		"options":{"type":"object","properties":{
			"count":{"type":"integer","x-mcp-header":"Count"},
			"fresh":{"type":"boolean","x-mcp-header":"Fresh"}
		}}
	}}}]`
	const text = "rye\r\nX-Meadow: west"
	config, v, f := behind(t, mcptest.Script{Era: "new", More: tools})
	f.set(func(_ http.ResponseWriter, r *http.Request, body string) bool {
		var request struct {
			Method string
			Params struct {
				Meta struct {
					Version      string                         `json:"io.modelcontextprotocol/protocolVersion"`
					Client       struct{ Name, Version string } `json:"io.modelcontextprotocol/clientInfo"`
					Capabilities map[string]any                 `json:"io.modelcontextprotocol/clientCapabilities"`
					Progress     string                         `json:"progressToken"`
				} `json:"_meta"`
				Notifications struct{ ToolsListChanged bool }
			}
		}
		if err := json.Unmarshal([]byte(body), &request); err != nil {
			t.Error(err)
		}
		if request.Method == "initialize" {
			return false
		}
		meta := request.Params.Meta
		if meta.Version != mcptest.NewVersion || meta.Client.Name != "bakery" || meta.Client.Version != "1" || meta.Capabilities == nil || len(meta.Capabilities) != 0 {
			t.Errorf("%s: %+v", request.Method, meta)
		}
		if request.Method == "subscriptions/listen" && !request.Params.Notifications.ToolsListChanged {
			t.Errorf("no subscription in %s", body)
		}
		if request.Method == "tools/call" {
			h := r.Header
			if meta.Progress == "" || h.Get("Mcp-Name") != "echo" || h.Get("Mcp-Param-Count") != "2" || h.Get("Mcp-Param-Fresh") != "false" ||
				h.Get("Mcp-Param-Tone") != "=?base64?"+base64.StdEncoding.EncodeToString([]byte(text))+"?=" || h.Get("X-Meadow") != "north" {
				t.Errorf("the call: %s, %v", body, h)
			}
		}
		return false
	})
	open(t, config, v)
	v.journal.Wait(t, "listening", 1)
	if got := v.call(t, "echo", `{"text":"rye\r\nX-Meadow: west","options":{"count":2,"fresh":false}}`); got.Text != text {
		t.Errorf("echo: %+v", got)
	}
}

func TestHeaderAnnotations(t *testing.T) {
	const field = `{"type":"string","x-mcp-header":"Tone"}`
	for schema, valid := range map[string]bool{
		field:                                   false,
		`{"properties":{"text":` + field + `}}`: true,
		`{"default":` + field + `}`:             true,
		`{"properties":{"text":{"type":"string","x-mcp-header":"two words"}}}`:           false,
		`{"properties":{"text":{"type":"number","x-mcp-header":"Tone"}}}`:                false,
		`{"properties":{"a":` + field + `,"b":{"type":"string","x-mcp-header":"tone"}}}`: false,
		`{"properties":{"list":{"items":` + field + `}}}`:                                false,
		`{"oneOf":[{"properties":{"text":` + field + `}}]}`:                              false,
		`{"$defs":{"text":` + field + `}}`:                                               false,
	} {
		var input any
		if err := json.Unmarshal([]byte(schema), &input); err != nil {
			t.Fatal(err)
		}
		if _, ok := headersOf(input); ok != valid {
			t.Errorf("%s: valid = %t", schema, ok)
		}
	}
	for _, text := range []string{"=?base64?dGV4dA==?=", " leading", "a\tb", "café"} {
		if got := headerValue(text); got != "=?base64?"+base64.StdEncoding.EncodeToString([]byte(text))+"?=" {
			t.Errorf("header for %q: %q", text, got)
		}
	}
}

// The first call waits until the second has its answer. Cancelling it
// must leave the connection and the other calls alone.
func TestOverlappingCalls(t *testing.T) {
	for _, w := range ways {
		t.Run(string(w), func(t *testing.T) {
			v := connect(t, w, mcptest.Script{Era: "new"})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := v.Call(ctx, "wait", nil, nil)
				done <- err
			}()
			v.journal.Wait(t, "call wait", 1)
			if got := v.call(t, "echo", `{"text":"second"}`); got.Text != "second" {
				t.Errorf("second: %+v", got)
			}
			cancel()
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Errorf("first: %v", err)
			}
			v.journal.Wait(t, "cancelled wait", 1)
			if got := v.call(t, "count", ""); got.Text != "3" {
				t.Errorf("third: %+v", got)
			}
		})
	}
}

// What happens after delivery can never be proof that the tool didn't run.
func TestUncertainDelivery(t *testing.T) {
	for _, trouble := range []string{"redirect", "refused resume", "wrong id"} {
		t.Run(trouble, func(t *testing.T) {
			config, v, f := behind(t, mcptest.Script{Era: "old"})
			config.Wrap = func(next http.RoundTripper) http.RoundTripper {
				return carrier(func(r *http.Request) (*http.Response, error) {
					if r.Method == http.MethodGet && r.Header.Get(eventHeader) == "1" {
						return nil, &UndoneError{Err: errors.New("resume refused")}
					}
					return next.RoundTrip(r)
				})
			}
			open(t, config, v)
			var calls atomic.Int32
			f.set(func(w http.ResponseWriter, r *http.Request, body string) bool {
				if !isCall(body) {
					return false
				}
				calls.Add(1)
				switch trouble {
				case "redirect":
					http.Redirect(w, r, "/another", http.StatusTemporaryRedirect)
				case "refused resume":
					w.Header().Set("Content-Type", eventStream)
					_, _ = io.WriteString(w, "id: 1\ndata:\n\n")
				case "wrong id":
					w.Header().Set("Content-Type", "application/json")
					_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":"%s","result":{"content":[]}}`, idOf(body))
				}
				return true
			})
			e := v.fails(t.Context(), t, "echo")
			if e.NotRun || calls.Load() != 1 || trouble == "refused resume" && !strings.Contains(e.Text, "resume refused") {
				t.Errorf("%d calls, error %+v", calls.Load(), e)
			}
		})
	}
}

// Some encoders send null rather than omitting unused envelope fields.
func TestNullFields(t *testing.T) {
	const refusal = `{"jsonrpc":"2.0","id":%s,"result":null,"params":null,"error":{"code":-32602,"message":"no flour"}}`
	t.Run("stdio", func(t *testing.T) {
		var token string
		answers := make(chan message, 1)
		p := &process{
			sieve:   &sieve{progress: func(s string) { token = s }},
			waiting: map[string]chan message{"7": answers},
		}
		progress := `{"jsonrpc":"2.0","id":null,"method":"notifications/progress","params":{"progressToken":"knead"}}`
		if err := p.listen(strings.NewReader(progress + "\n" + fmt.Sprintf(refusal, "7") + "\n")); !errors.Is(err, io.EOF) {
			t.Fatal(err)
		}
		if token != "knead" {
			t.Error("lost the progress notification")
		}
		select {
		case got := <-answers:
			if got.Error == nil || got.Error.Message != "no flour" {
				t.Errorf("answer: %+v", got)
			}
		default:
			t.Error("the caller is still waiting for the refusal")
		}
	})
	t.Run("http", func(t *testing.T) {
		config, v, f := behind(t, mcptest.Script{})
		open(t, config, v)
		f.set(func(w http.ResponseWriter, _ *http.Request, body string) bool {
			if !isCall(body) {
				return false
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, refusal, idOf(body))
			return true
		})
		if got := v.call(t, "echo", ""); !got.BadArguments || got.Text != "no flour" {
			t.Errorf("refusal: %+v", got)
		}
	})
}

// A missing method is different from a missing endpoint or session.
func TestMethodNotFoundOverHTTP(t *testing.T) {
	for _, method := range []string{"initialize", "tools/list"} {
		t.Run(method, func(t *testing.T) {
			config, v, f := behind(t, mcptest.Script{Era: "new"})
			f.set(func(w http.ResponseWriter, _ *http.Request, body string) bool {
				if !strings.Contains(body, `"method":"`+method+`"`) {
					return false
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"no such method"}}`, idOf(body))
				return true
			})
			open(t, config, v)
			if v.journal.Count("server/discover") != 1 || (len(v.Tools()) == 0) != (method == "tools/list") {
				t.Errorf("%d tools, got %v", len(v.Tools()), v.journal.Lines())
			}
		})
	}
	for _, status := range []int{http.StatusNotFound, http.StatusUnauthorized, http.StatusServiceUnavailable} {
		config, _, f := behind(t, mcptest.Script{})
		f.set(func(w http.ResponseWriter, _ *http.Request, body string) bool {
			id := idOf(body)
			if status == http.StatusNotFound {
				id = `"another"`
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"not here"}}`, id)
			return true
		})
		c, err := Connect(t.Context(), config)
		if e := failure(t, c, err); e.Status != status || len(f.seen) != 1 {
			t.Errorf("HTTP %d: %d requests, error %+v", status, len(f.seen), e)
		}
	}
}

func TestLateSessionID(t *testing.T) {
	for _, established := range []bool{false, true} {
		config, v, f := behind(t, mcptest.Script{Era: "old", Sessions: established})
		f.set(func(w http.ResponseWriter, r *http.Request, body string) bool {
			if !established && r.Header.Get(sessionHeader) != "" {
				t.Error("adopted a session id after initialize")
			}
			if isCall(body) || !established && strings.Contains(body, `"tools/list"`) {
				w.Header().Set(sessionHeader, "late")
			}
			return false
		})
		open(t, config, v)
		if established {
			if e := v.fails(t.Context(), t, "echo"); e.NotRun || !strings.Contains(e.Text, "another session") {
				t.Errorf("changed session: %+v", e)
			}
		} else if got := v.call(t, "echo", `{"text":"loaf"}`); got.Text != "loaf" {
			t.Errorf("answer: %+v", got)
		}
	}
}

func TestLongHTTPError(t *testing.T) {
	for _, kind := range []string{"application/json", "application/problem+json", "text/html", "text/plain", ""} {
		t.Run(kind, func(t *testing.T) {
			config, v, f := behind(t, mcptest.Script{})
			open(t, config, v)
			f.set(func(w http.ResponseWriter, _ *http.Request, body string) bool {
				if !isCall(body) {
					return false
				}
				if kind == "" {
					w.Header()["Content-Type"] = nil // don't let net/http choose one
				} else {
					w.Header().Set("Content-Type", kind)
				}
				w.WriteHeader(http.StatusBadRequest)
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"refused %s/2: %s"}}`, idOf(body), key, strings.Repeat("flour ", 2000))
				return true
			})
			e := v.fails(t.Context(), t, "echo")
			if e.Status != 400 || !strings.HasPrefix(e.Said, "refused ***: flour") || len(e.Said) > maxWords+3 || strings.Contains(e.Text, key) {
				t.Errorf("error: %d, %d bytes, %.80s", e.Status, len(e.Said), e.Text)
			}
		})
	}
}

func TestPlainErrorRedactsBeforeCutting(t *testing.T) {
	w := &web{clean: newBlank(Config{Secrets: []string{key}})}
	for _, test := range []struct {
		body io.Reader
		want string
	}{
		{strings.NewReader("no" + strings.Repeat(" ", 4096-10) + key + " today"), "no *** today"},
		{io.MultiReader(strings.NewReader("no "+key[:8]), iotest.ErrReader(io.ErrUnexpectedEOF)), ""},
		{strings.NewReader(`{"detail":"Not authenticated"}`), `{"detail":"Not authenticated"}`},
		{strings.NewReader(`{bakery} is suspended`), `{bakery} is suspended`},
	} {
		d := &delivery{}
		resp := &http.Response{StatusCode: http.StatusForbidden, Header: http.Header{"Content-Type": {"text/plain"}}, Body: io.NopCloser(test.body)}
		err := w.failed(d, resp, message{})
		_ = resp.Body.Close()
		e := d.wrong(err)
		if e.Said != test.want || strings.Contains(e.Text, key[:8]) {
			t.Error("the failure omitted the explanation or exposed part of the key")
		}
	}
}

func TestCompleteErrorBeforeDisconnect(t *testing.T) {
	const refusal = `{"jsonrpc":"2.0","id":3,"error":{"code":-32602,"message":"no flour"}}`
	body := io.MultiReader(strings.NewReader(refusal), iotest.ErrReader(io.ErrUnexpectedEOF))
	resp := &http.Response{Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(body)}
	text, answer := failureBody(resp, message{Method: "tools/call", ID: json.RawMessage("3")})
	_ = resp.Body.Close()
	if text != "no flour" || answer == nil || answer.Code != invalidParams {
		t.Errorf("lost the complete error: %s, %v", text, answer)
	}
}

type heldOpen struct{ done <-chan struct{} }

func (r heldOpen) Read([]byte) (int, error) {
	<-r.done
	return 0, context.Canceled
}

func TestErrorPageHeldOpen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := &web{address: "https://bakery.example", clean: newBlank(Config{})}
		w.next = carrier(func(req *http.Request) (*http.Response, error) {
			_ = req.Body.Close()
			page := io.MultiReader(strings.NewReader(strings.Repeat("<p>busy</p>", 600)), heldOpen{req.Context().Done()})
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(page), Header: http.Header{"Content-Type": {"text/html"}}}, nil
		})
		d := &delivery{}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		_, err := w.send(context.WithValue(ctx, deliveryKey{}, d), message{Method: "tools/call", ID: json.RawMessage("3")})
		if e := d.wrong(err); ctx.Err() != nil || e.Status != 503 || e.Said != "" {
			t.Errorf("waited for cancellation or lost the status: %v, %v", ctx.Err(), e)
		}
	})
}
