package mcp

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
)

// stale fails the next write on a previously good connection, before
// any part of the request reaches the server.
type stale struct {
	net.Conn
	fail *atomic.Bool
}

func (c stale) Write(p []byte) (int, error) {
	if c.fail.Swap(false) {
		return 0, syscall.EPIPE
	}
	return c.Conn.Write(p)
}

func TestRetryOnlyBeforeWriting(t *testing.T) {
	for name, test := range map[string]struct {
		before bool
		header string
	}{
		"before writing":         {before: true},
		"after delivery":         {},
		"idempotency key":        {header: "Idempotency-Key"},
		"legacy idempotency key": {header: "X-Idempotency-Key"},
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			url := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil || !strings.Contains(string(body), `"tools/call"`) {
					t.Error("incomplete request")
				}
				if calls.Add(1) == 2 && !test.before {
					panic(http.ErrAbortHandler) // the tool ran but the reply was lost
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			config := Config{URL: url}
			if test.header != "" {
				config.Headers = map[string]string{test.header: "bake"}
			}
			w, err := newWeb(config, newBlank(config), nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(w.base.CloseIdleConnections)
			var fail atomic.Bool
			dial := w.base.DialContext
			w.base.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
				c, err := dial(ctx, network, address)
				if err != nil {
					return nil, err
				}
				return stale{c, &fail}, nil
			}
			post := func(id string) error {
				d := &delivery{}
				ctx := context.WithValue(t.Context(), deliveryKey{}, d)
				m := message{RPC: "2.0", ID: json.RawMessage(id), Method: "tools/call"}
				resp, err := w.open(ctx, http.MethodPost, m, "")
				if err != nil {
					return d.wrong(err)
				}
				return resp.Body.Close()
			}
			if err := post("1"); err != nil {
				t.Fatal(err)
			}
			fail.Store(test.before)
			err = post("2")
			if test.before {
				if err != nil || fail.Load() {
					t.Errorf("the stale connection wasn't replaced: %v", err)
				}
			} else if e := failure(t, nil, err); e.NotRun {
				t.Error("a lost reply doesn't mean the tool didn't run")
			}
			if calls.Load() != 2 {
				t.Errorf("server got %d calls, want 2", calls.Load())
			}
		})
	}
}

// HTTP/2 can ask for a fresh body after writing the original one. Even
// on a reused connection it must not get one for a delivered tool call.
func TestHTTP2CannotRewind(t *testing.T) {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusNoContent)
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	base := server.Client().Transport
	transport := wire{carrier(func(req *http.Request) (*http.Response, error) {
		resp, err := base.RoundTrip(req)
		if err == nil && req.GetBody != nil {
			if body, err := req.GetBody(); err == nil {
				_ = body.Close()
				t.Error("the transport could send the body again")
			}
		}
		return resp, err
	})}
	for range 2 {
		ctx := context.WithValue(t.Context(), deliveryKey{}, &delivery{})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, strings.NewReader("knead"))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := transport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.ProtoMajor != 2 {
			t.Fatalf("tested %s instead of HTTP/2", resp.Proto)
		}
	}
}

// A connection can go away after it is chosen but before the transport
// starts reading the body. Track the replacement body just as carefully.
func TestRetryBeforeReadingBody(t *testing.T) {
	transport := wire{carrier(func(req *http.Request) (*http.Response, error) {
		_ = req.Body.Close()
		body, err := req.GetBody()
		if err != nil {
			t.Fatalf("could not replace the unread body: %v", err)
		}
		defer func() { _ = body.Close() }()
		if b, err := io.ReadAll(body); err != nil || string(b) != "knead" {
			t.Fatalf("replacement body: %q, %v", b, err)
		}
		if again, err := req.GetBody(); err == nil {
			_ = again.Close()
			t.Error("the replacement could be replayed after delivery")
		}
		return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}, nil
	})}
	ctx := context.WithValue(t.Context(), deliveryKey{}, &delivery{})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://bakery.example", strings.NewReader("knead"))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
}
