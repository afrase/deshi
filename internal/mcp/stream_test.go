package mcp

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/afrase/deshi/internal/mcp/mcptest"
)

// readUntil tells how the reading of a body ended.
type readUntil struct {
	io.ReadCloser

	end chan error
}

func (r readUntil) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if err != nil {
		select {
		case r.end <- err:
		default: // it was told
		}
	}
	return n, err
}

// The stream of an answer ends a little after the answer. It is read until then
// although the caller goes on at once, so the next call finds the connection free.
func TestCallsShareAConnection(t *testing.T) {
	config, v, f := behind(t, mcptest.Script{Era: "new"})
	ends := make(chan error, 1)
	config.Wrap = func(next http.RoundTripper) http.RoundTripper {
		return carrier(func(r *http.Request) (*http.Response, error) {
			resp, err := next.RoundTrip(r)
			if err == nil && r.Header.Get(methodHeader) == "tools/call" {
				resp.Body = readUntil{resp.Body, ends}
			}
			return resp, err
		})
	}
	open(t, config, v)
	answered := make(chan struct{})
	connections := map[string]bool{}
	f.set(func(w http.ResponseWriter, r *http.Request, body string) bool {
		if !isCall(body) {
			return false
		}
		connections[r.RemoteAddr] = true
		w.Header().Set("Content-Type", eventStream)
		_, _ = fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"resultType\":\"complete\",\"content\":[]}}\n\n", idOf(body))
		_ = http.NewResponseController(w).Flush()
		<-answered
		return true
	})
	for range 5 {
		ctx, cancel := context.WithCancel(t.Context())
		if _, err := v.Call(ctx, "echo", nil, nil); err != nil {
			t.Error(err)
		}
		cancel()
		answered <- struct{}{}
		if err := <-ends; err != io.EOF { //nolint:errorlint // a reader gives it as it is
			t.Errorf("the stream was cut: %v", err)
		}
	}
	if len(connections) != 1 {
		t.Errorf("5 calls took %d connections", len(connections))
	}
}

func TestResumeWithProgress(t *testing.T) {
	config, v, f := behind(t, mcptest.Script{Era: "old", Sessions: true})
	var interrupted atomic.Bool
	config.Wrap = func(next http.RoundTripper) http.RoundTripper {
		return carrier(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get(eventHeader) == "3" && !interrupted.Swap(true) {
				return nil, io.ErrUnexpectedEOF
			}
			return next.RoundTrip(r)
		})
	}
	open(t, config, v)
	var calls, gets atomic.Int32
	var id atomic.Value
	f.set(func(w http.ResponseWriter, r *http.Request, body string) bool {
		switch {
		case isCall(body):
			calls.Add(1)
			id.Store(idOf(body))
			w.Header().Set("Content-Type", eventStream)
			_, _ = io.WriteString(w, "id: 1\ndata:\n\n")
		case r.Method == http.MethodGet && r.Header.Get(eventHeader) != "":
			n := gets.Add(1)
			if r.Header.Get(eventHeader) != strconv.Itoa(int(n)) || r.Header.Get(sessionHeader) == "" {
				t.Errorf("GET %d: %v", n, r.Header)
			}
			w.Header().Set("Content-Type", eventStream)
			if n < 9 {
				_, _ = fmt.Fprintf(w, "id: %d\ndata:\n\n", n+1)
			} else {
				_, _ = fmt.Fprintf(w, `data: {"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"baked"}]}}`+"\n\n", id.Load())
			}
		default:
			return false
		}
		return true
	})
	got, err := v.Call(t.Context(), "echo", nil, nil)
	if err != nil || got.Text != "baked" || calls.Load() != 1 || !interrupted.Load() || gets.Load() != 9 {
		t.Errorf("%d calls, %d resumes: %+v, %v", calls.Load(), gets.Load(), got, err)
	}
}

func TestResumeWithoutProgress(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusServiceUnavailable, http.StatusUnauthorized} {
		config, v, f := behind(t, mcptest.Script{Era: "old"})
		open(t, config, v)
		var calls, gets atomic.Int32
		f.set(func(w http.ResponseWriter, r *http.Request, body string) bool {
			switch {
			case isCall(body):
				calls.Add(1)
			case r.Method == http.MethodGet && r.Header.Get(eventHeader) == "1":
				if gets.Add(1) > 5 || status != http.StatusOK {
					w.WriteHeader(status)
					return true
				}
			default:
				return false
			}
			w.Header().Set("Content-Type", eventStream)
			_, _ = io.WriteString(w, "id: 1\ndata:\n\n")
			return true
		})
		want := int32(5)
		if status == http.StatusUnauthorized {
			want = 1
		}
		e := v.fails(t.Context(), t, "echo")
		if calls.Load() != 1 || gets.Load() != want || e.NotRun || e.Status != 0 {
			t.Errorf("HTTP %d: %d calls, %d resumes: %+v", status, calls.Load(), gets.Load(), e)
		}
	}
}
