package mcp

import (
	"context"
	"io"
	"net/http"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/afrase/deshi/internal/mcp/mcptest"
)

func isReply(body string) bool {
	return strings.Contains(body, `"result"`) && !strings.Contains(body, `"method"`)
}

// closes checks that a connection ends, whatever the server does.
func (v *visit) closes(t *testing.T) {
	t.Helper()
	over := make(chan struct{})
	go func() {
		defer close(over)
		v.Close()
	}()
	wait(t, over, "the end of the connection")
}

// A server may ask something and never take the answer. That holds up nobody.
func TestAnAnswerThatIsNeverTaken(t *testing.T) {
	config, v, f := behind(t, mcptest.Script{Era: "old", Flood: "ping"})
	came := make(chan struct{}, maxAsked)
	f.set(func(_ http.ResponseWriter, r *http.Request, body string) bool {
		if !isReply(body) {
			return false
		}
		if r.Header.Get("X-Meadow") != "north" {
			t.Errorf("an answer has the headers %v", r.Header)
		}
		came <- struct{}{}
		<-r.Context().Done()
		return true
	})
	open(t, config, v)
	for range maxAsked {
		wait(t, came, "the answers")
	}
	v.journal.Wait(t, "flooded", 1)
	v.call(t, "echo", "{}")
	began := time.Now()
	v.closes(t)
	if took := time.Since(began); took > replyLimit/2 {
		t.Errorf("the end took %s", took)
	}
	if len(came) > 0 {
		t.Errorf("%d answers more were sent", len(came))
	}
}

// Nor does it hold up a start that is called off.
func TestAStartWithAnAnswerThatIsNeverTaken(t *testing.T) {
	set(t, &startLimit, 100*time.Millisecond)
	set(t, &replyLimit, time.Hour)
	config, _, f := behind(t, mcptest.Script{Era: "old"})
	f.set(func(w http.ResponseWriter, r *http.Request, body string) bool {
		if !isReply(body) {
			w.Header().Set("Content-Type", eventStream)
			_, _ = io.WriteString(w, "data: {\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"ping\"}\n\n")
			_ = http.NewResponseController(w).Flush()
		}
		<-r.Context().Done()
		return true
	})
	over := make(chan struct{})
	go func() {
		defer close(over)
		if c, err := Connect(t.Context(), config); err == nil {
			t.Errorf("connected: %+v", c)
		}
	}()
	wait(t, over, "the end of the start")
}

// Whatever a server sends without an end takes no memory and no goroutines.
func TestFloodOfMessages(t *testing.T) {
	for _, w := range []way{program, events} {
		for _, method := range []string{"ping", "notifications/message", "notifications/progress", "notifications/tools/list_changed"} {
			t.Run(string(w)+" "+method, func(t *testing.T) {
				var before, after runtime.MemStats
				runtime.GC()
				runtime.ReadMemStats(&before)
				goroutines := runtime.NumGoroutine()
				v := connect(t, w, mcptest.Script{Era: "old", Flood: method})
				v.journal.Wait(t, "flooded", 1)
				if n := runtime.NumGoroutine() - goroutines; n > 200 {
					t.Errorf("there are %d goroutines more", n)
				}
				runtime.GC()
				runtime.ReadMemStats(&after)
				if after.HeapAlloc > before.HeapAlloc+20<<20 {
					t.Errorf("%d MiB are kept", (after.HeapAlloc-before.HeapAlloc)>>20)
				}
				v.closes(t)
			})
		}
	}
}

// Only complete events count. A notification or a message that isn't
// for this client still advances the position in a stream.
func TestEventStream(t *testing.T) {
	const result = `data: {"jsonrpc":"2.0","id":1,` + "\n" + `data: "result":{}}` + "\n\n"
	const change = `data: {"jsonrpc":"2.0","method":"notifications/tools/list_changed"}`
	const progress = `data: {"jsonrpc":"2.0","method":"notifications/progress","params":{"progressToken":"call-1"}}`
	for from, want := range map[string]string{
		": warm\n\n: warm\n" + result:                            "",
		"id: 7\nretry: 10\ndata:\n\n" + result:                   "",
		"event: message\r\n" + change + "\r\n\r\n" + result:      "changed",
		"event: news\nid: 3\n" + change + "\n\n" + result:        "",
		"flour\n\n" + strings.TrimSuffix(result, "\n\n"):         "",
		"id: 4\n" + change + "\n\n" + progress + "\n\n" + result: "changed call-1",
	} {
		var heard []string
		w := &web{sieve: &sieve{changed: func() { heard = append(heard, "changed") }, progress: func(token string) { heard = append(heard, token) }}}
		var h hearer
		got, err := h.read(iotest.OneByteReader(strings.NewReader(from)), w, message{ID: []byte("1")})
		if err != nil || string(got.Result) != "{}" || strings.Join(heard, " ") != want {
			t.Errorf("of %q it gives %+v, %q, %v", from, got, heard, err)
		}
		if strings.Contains(from, "id: ") && h.id == "" || strings.Contains(from, "retry:") && h.pause != 10*time.Millisecond {
			t.Errorf("of %q the position is %+v", from, h)
		}
	}
	body := io.MultiReader(strings.NewReader("id: 1\ndata: {"), iotest.ErrReader(io.ErrUnexpectedEOF))
	var h hearer
	if _, err := h.read(body, &web{}, message{}); err == nil || h.id != "" {
		t.Errorf("of half an event it gives %+v, %v", h, err)
	}
}

func TestResumePosition(t *testing.T) {
	for stream, want := range map[string]string{
		"id: 1\n\nretry: 1\n\n":   "1",
		"id: 1\n\nid:\n\n":        "",
		"id: 1\n\nid: 2\x00\n\n":  "1",
		"id: 1\n\nid: 2\ndata: {": "1",
	} {
		var h hearer
		if _, err := h.read(strings.NewReader(stream), &web{}, message{}); err == nil || h.id != want {
			t.Errorf("after %q: position %q, %v", stream, h.id, err)
		}
	}
}

// Nobody takes an answer until all three requests are in.
type answers struct {
	server
	in chan message
}

func (a answers) send(ctx context.Context, m message) (message, error) {
	select {
	case a.in <- m:
		return message{}, nil
	case <-ctx.Done():
		return message{}, ctx.Err()
	}
}

func TestServerQuestions(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), replyLimit)
	defer cancel()
	s := &sieve{life: ctx}
	to := answers{in: make(chan message)}
	for _, m := range decode([]byte(`[
		{"jsonrpc":"2.0","id":1,"method":"ping"},
		{"jsonrpc":"2.0","id":1,"method":"ping"},
		{"jsonrpc":"2.0","id":"1","method":"roots/list"}
	]`)) {
		s.handle(m, to)
	}
	s.mu.Lock()
	n := s.taken
	s.mu.Unlock()
	if n != 2 {
		t.Fatalf("%d replies for two distinct requests", n)
	}
	got := map[string]message{}
	for range n {
		select {
		case m := <-to.in:
			got[string(m.ID)] = m
		case <-ctx.Done():
			t.Fatal("no answer")
		}
	}
	if string(got["1"].Result) != "{}" || got[`"1"`].Error == nil || got[`"1"`].Error.Code != -32601 {
		t.Errorf("replies: %+v", got)
	}
}
