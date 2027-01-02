package engine

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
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

// The log supplies the same messages and tools after a connection edit.
// The connection still supplies the extra fields, also in a fork.
func TestRequestAfterAConnectionEdit(t *testing.T) {
	both(t, func(t *testing.T, over API) {
		t.Helper()
		b := newBakery(t, nil, fake.Reply{fake.Thinking("Checking."), fake.Text("Done.")}, yes)
		b.over(over)
		c := b.create()
		c.asks("First")
		c.asks("Second")
		b.must(c.Close(t.Context()))

		render := func(s *Session) []byte {
			t.Helper()
			records, err := s.recorded(t.Context())
			b.must(err)
			for i, r := range slices.Backward(records) {
				if _, ok := r.Body.(log.Request); ok {
					records = records[:i]
					break
				}
			}
			conn, opts, moved, err := b.modelOf(records)
			b.must(err)
			if moved {
				t.Fatal("the model changed")
			}
			req, _, err := s.request(records, conn, opts, false)
			b.must(err)
			a, err := b.adapter(t.Context(), conn, opts.API, s.id, "")
			b.must(err)
			body, err := a.Build(req)
			b.must(err)
			return body
		}
		before, err := b.Open(t.Context(), c.id)
		b.must(err)
		original := b.last().Body
		if !bytes.Equal(render(before), original) {
			t.Fatal("reopening changed the request")
		}
		b.must(before.Close(t.Context()))
		extra := json.RawMessage(`{"temperature":0.5}`)
		b.edit(func(c *Connection) { c.Extra = map[API]json.RawMessage{over: extra} })
		reopened, err := b.Open(t.Context(), c.id)
		b.must(err)
		fork, err := reopened.Fork(t.Context(), 0, "")
		b.must(err)
		want := append(bytes.Clone(original[:len(original)-1]), ',')
		want = append(want, extra[1:]...)
		for _, s := range []*Session{reopened, fork} {
			got := render(s)
			if !bytes.Equal(got, want) || !bytes.Equal(got, render(s)) {
				t.Error("the edited connection did not give stable requests")
			}
		}
	})
}
