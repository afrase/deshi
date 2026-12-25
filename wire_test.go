package deshi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/api/completions"
	"github.com/afrase/deshi/internal/api/messages"
	"github.com/afrase/deshi/internal/api/responses"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// The real adapter with no network between it and the fake server, for the
// random chats.

func adapterTo(server *fake.Server, over string) api.Adapter {
	transport := roundTripper(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		defer func() { _ = r.Body.Close() }()
		func() {
			defer func() {
				// How the server drops a connection. The reply ends early then.
				if p := recover(); p != nil && p != http.ErrAbortHandler { //nolint:errorlint // a panic's value, not an error
					panic(p)
				}
			}()
			server.ServeHTTP(w, r)
		}()
		return w.Result(), nil
	})
	conn := api.Connection{URL: "http://oven.example", Root: "/v1", RootKnown: true, Key: "k", HTTP: &http.Client{Transport: transport}}
	switch API(over) {
	case APIResponses:
		return responses.New(conn)
	case APIChat:
		return completions.New(conn)
	default:
		return messages.New(conn)
	}
}

func wireBody(t *testing.T, server *fake.Server, by log.By, req view.Request) []byte {
	t.Helper()
	body, err := adapterTo(server, by[0]).Build(api.Request{
		Chat: req, Model: by[2], Adaptive: by[0] == "messages",
		Image: func(i log.Image) ([]byte, error) { return []byte(i.File), nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// pieces gives a request's blocks as a server would see them, each with its
// role. Requests are compared by them, since two of the user's messages in a
// row are one.
func pieces(t *testing.T, over string, req view.Request) []string {
	t.Helper()
	return blocks(t, fake.Request{Body: wireBody(t, nil, log.By{over, "", "any"}, req)})
}

// call sends a request and reads the reply.
func call(t *testing.T, server *fake.Server, by log.By, req view.Request) (log.Reply, error) {
	t.Helper()
	body := wireBody(t, server, by, req)
	reply, err := adapterTo(server, by[0]).Stream(t.Context(), body, func(api.Delta) {})
	if v := server.Violations(); v != nil {
		t.Fatalf("the server found: %q\nin %s", v, body)
	}
	return reply, err
}
