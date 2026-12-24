package api

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func quiet() *log.Logger { return log.New(io.Discard, "", 0) }

// roundTrip is a server without a network, so that a test can have its own
// clock.
type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func respond(body io.Reader) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK, Header: http.Header{"Request-Id": {"req_1"}}, Body: io.NopCloser(body),
	}
}

func offline(f roundTrip) *Connection {
	return &Connection{URL: "http://oven.example", HTTP: &http.Client{Transport: f}}
}

func TestEvents(t *testing.T) {
	const stream = ": keep open\r\n\r\nevent: loaf\r\ndata: {\"a\":1}\r\n\r\n" +
		"data:one\nid: 7\ndata:  two\n\n\n\ndata: [DONE]\n\ndata: lost"
	c := offline(func(*http.Request) (*http.Response, error) { return respond(strings.NewReader(stream)), nil })
	events, err := c.Post(t.Context(), "/bake", http.Header{}, []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	defer events.Close()
	var got []string
	for {
		data, err := events.Next()
		if err != nil {
			if want := "broken: the connection ended before the reply did"; err.Error() != want {
				t.Errorf("got %v", err)
			}
			break
		}
		got = append(got, string(data))
	}
	if want := "{\"a\":1}|one\n two|[DONE]"; strings.Join(got, "|") != want {
		t.Errorf("got %q", got)
	}
	e, ok := errors.AsType[*Error](events.Failure([]byte(`{"error":{"type":"rate_limit_error","message":"Slow"}}`)))
	if want := (Error{Kind: RateLimit, Code: "rate_limit_error", Message: "Slow", RequestID: "req_1"}); !ok || *e != want {
		t.Errorf("got %+v", e)
	}
}

// slow gives one piece after each pause.
type slow struct {
	pause  time.Duration
	pieces []string
	stop   <-chan struct{}
}

func (s *slow) Read(p []byte) (int, error) {
	if len(s.pieces) == 0 {
		<-s.stop
		return 0, errors.New("cancelled")
	}
	select {
	case <-time.After(s.pause):
	case <-s.stop:
		return 0, errors.New("cancelled")
	}
	n := copy(p, s.pieces[0])
	s.pieces = s.pieces[1:]
	return n, nil
}

func TestSilence(t *testing.T) {
	const words = "broken: the server sent nothing for 5m0s"
	// Time passes at once in here.
	synctest.Test(t, func(t *testing.T) {
		begin := time.Now()
		c := offline(func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		})
		if _, err := c.Post(t.Context(), "/bake", http.Header{}, []byte(`{}`)); err == nil || err.Error() != words {
			t.Errorf("no answer: %v", err)
		}
		if took := time.Since(begin); took != 5*time.Minute {
			t.Errorf("it took %s", took)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		begin := time.Now()
		c := offline(func(r *http.Request) (*http.Response, error) {
			// 100 KB at a very slow line's pace.
			buf := make([]byte, 10<<10)
			for more := true; more; {
				time.Sleep(4 * time.Minute)
				n, _ := r.Body.Read(buf)
				more = n > 0
			}
			return respond(&slow{4 * time.Minute, []string{"data: a\n\n", ": still here\n", ": still here\n", "data: b\n\n"}, r.Context().Done()}), nil
		})
		events, err := c.Post(t.Context(), "/bake", http.Header{}, make([]byte, 100<<10))
		if err != nil {
			t.Fatal(err)
		}
		defer events.Close()
		for _, want := range []string{"a", "b"} {
			data, err := events.Next()
			if err != nil || string(data) != want {
				t.Fatalf("got %q, %v", data, err)
			}
			time.Sleep(time.Hour) // a caller may take its time
		}
		if _, err := events.Next(); err == nil || err.Error() != words {
			t.Errorf("after the last byte: %v", err)
		}
		if want := (11+4)*4*time.Minute + 2*time.Hour + 5*time.Minute; time.Since(begin) != want {
			t.Errorf("it took %s, want %s", time.Since(begin), want)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		c := offline(func(r *http.Request) (*http.Response, error) {
			return respond(&slow{time.Second, nil, r.Context().Done()}), nil
		})
		c.Silence = time.Minute
		begin := time.Now()
		if err := c.Get(t.Context(), "/bake", nil, http.Header{}, "", nil); err == nil || time.Since(begin) != time.Minute {
			t.Errorf("a limit of its own: %v after %s", err, time.Since(begin))
		}
	})
}

func TestTheCallerGivesUp(t *testing.T) {
	arrived := make(chan struct{})
	c := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // only then a server sees that the client left
		if strings.HasPrefix(r.URL.Path, "/half") {
			answer{status: 200, body: "data: a\n\n"}.ServeHTTP(w, r)
			_ = http.NewResponseController(w).Flush()
		}
		arrived <- struct{}{}
		<-r.Context().Done()
	}))
	ctx, cancel := context.WithCancel(t.Context())
	go func() { <-arrived; cancel() }()
	if _, err := c.Post(ctx, "/bake", http.Header{}, []byte(`{}`)); !errors.Is(err, context.Canceled) {
		t.Errorf("before an answer: %v", err)
	}
	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	events, err := c.Post(ctx, "/half/bake", http.Header{}, []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	defer events.Close()
	if data, err := events.Next(); err != nil || string(data) != "a" {
		t.Fatalf("got %q, %v", data, err)
	}
	<-arrived
	cancel()
	if _, err := events.Next(); !errors.Is(err, context.Canceled) {
		t.Errorf("inside an answer: %v", err)
	}
}

// endless repeats a line for ever.
type endless string

func (e endless) Read(p []byte) (int, error) {
	n := 0
	for n < len(p) {
		n += copy(p[n:], e)
	}
	return n, nil // the next one may begin in the middle, which is no matter
}

func TestAReplyHasALimit(t *testing.T) {
	more := strings.Repeat("more", 1<<10)
	// Neither an event nor a line has to end.
	for _, line := range []string{": " + more + "\n", "data: " + more + "\n", more} {
		c := offline(func(*http.Request) (*http.Response, error) { return respond(endless(line)), nil })
		if e := failed(t, c); e.Kind != Broken || !e.NoRetry || e.Message != "the reply is larger than 64 MiB" {
			t.Errorf("%.9q: %+v", line, e)
		}
	}
	var requested bool
	c := offline(func(*http.Request) (*http.Response, error) {
		requested = true
		r := respond(endless(more))
		r.StatusCode = 500
		return r, nil
	})
	if e := failed(t, c); !requested || e.Kind != ServerError || len(e.Message) != maxMessage {
		t.Errorf("an endless error: %+v", e)
	}
}
