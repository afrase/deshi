package mcp

import (
	"context"
	"fmt"
	"io"
	"net/http"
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
