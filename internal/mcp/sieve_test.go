package mcp

import (
	"bufio"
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
				if more := int64(after.HeapAlloc) - int64(before.HeapAlloc); more > 20<<20 {
					t.Errorf("%d MiB are kept", more>>20)
				}
				v.closes(t)
			})
		}
	}
}

// Of a stream that answers a call the SDK gets the answer, and enough to go on
// from the same place.
func TestStrained(t *testing.T) {
	const (
		result = `data: {"jsonrpc":"2.0","id":1,` + "\n" + `data: "result":{}}` + "\n\n"
		ping   = `{"jsonrpc":"2.0","id":"p","method":"ping"}`
	)
	read := func(from string) (string, []string, error) {
		var heard []string
		s := &sieve{changed: func() { heard = append(heard, "changed") }, progress: func(token string) { heard = append(heard, token) }}
		body := strained{from: bufio.NewReader(iotest.OneByteReader(strings.NewReader(from))), sieve: s}
		got, err := io.ReadAll(&body)
		return string(got), heard, err
	}
	for from, want := range map[string]string{
		": warm\n\n: warm\n" + result:                                                                            result,
		"id: 7\nretry: 10\ndata:\n\n":                                                                            "id: 7\nretry: 10\ndata:\n\n",
		"event: message\r\ndata: " + ping + "\r\n\r\n":                                                           "event: message\ndata: " + ping + "\n\n",
		"data: " + ping + "\n\ndata: " + ping + "\n\n":                                                           "data: " + ping + "\n\n", // the same request again
		"event: news\nid: 3\ndata: " + ping + "\n\n":                                                             "id: 3\n\n",
		"flour\n\n" + strings.TrimSuffix(result, "\n\n"):                                                         "flour\n\n" + result,
		"id: 4\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/tools/list_changed\"}\n\n":                 "id: 4\n\n",
		`data: {"jsonrpc":"2.0","method":"notifications/progress","params":{"progressToken":"call-1"}}` + "\n\n": "",
	} {
		got, heard, err := read(from)
		if got != want || err != nil {
			t.Errorf("of %q it gives %q, %v", from, got, err)
		}
		if strings.Contains(from, "changed") && (len(heard) != 1 || heard[0] != "changed") || strings.Contains(from, "call-1") && (len(heard) != 1 || heard[0] != "call-1") {
			t.Errorf("of %q it hears %q", from, heard)
		}
	}
	body := strained{from: bufio.NewReader(io.MultiReader(strings.NewReader("id: 1\ndata: {"), iotest.ErrReader(io.ErrUnexpectedEOF)))}
	if got, err := io.ReadAll(&body); len(got) > 0 || err == nil {
		t.Errorf("of half an event it gives %q, %v", got, err)
	}
}
