package engine

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/afrase/deshi/fake"
)

// Why an address doesn't work is said once.
func TestAnAddressWithNobodyThere(t *testing.T) {
	b := larder(t, nil)
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	b.must(b.SaveMCPServer(MCPServer{Name: "shop", Kind: MCPRemote, URL: gone.URL + "/mcp"}))
	if s := b.states()[0]; s.How != MCPFailed || !strings.HasPrefix(s.Err.Error(), "shop can't be reached: dial tcp ") {
		t.Errorf("got %+v", s)
	}
}

// farOven is a server that the harness gives up on.
type farOven struct {
	*oven

	clock clock
	alive chan func() // gets the function for a sign of life
}

func (f farOven) Call(ctx context.Context, _ string, _ json.RawMessage) (ToolResult, error) {
	ctx, alive, stop := f.clock.watch(ctx, 5*time.Minute)
	defer stop()
	f.alive <- alive
	<-ctx.Done()
	return ToolResult{Text: "Too late."}, context.Cause(ctx)
}

// A server that falls silent is given up, and one that shows signs of life
// after an hour. What is asked after it still runs.
func TestACallIsGivenUp(t *testing.T) {
	for name, c := range map[string]struct {
		signs int // of life; -1: they go on
		want  string
	}{
		"silent":        {0, "[no answer after N min. It may or may not have been done]"},
		"after a while": {3, "[no answer after N min. It may or may not have been done]"},
		"an hour":       {-1, "[no answer after N h 0 min. It may or may not have been done]"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, fake.Reply{uses(`{"server":"oven","tool":"clean","arguments":{}}`), fake.Command{Command: "echo rye"}}, fake.Reply{fake.Text("Fine.")})
			b.time.stop()
			far := farOven{newOven(nil), b.clock, make(chan func(), 1)}
			chat := b.create()
			chat.Serve(far)
			chat.say("Clean it")
			alive := <-far.alive
			if waits := b.time.asked(); len(waits) != 2 || waits[0] != 5*time.Minute || waits[1] != time.Hour {
				t.Fatalf("it waits %s", waits)
			}
			if c.signs < 0 {
				b.time.over(1)
			}
			for i := range c.signs {
				alive()
				alive()
				b.time.over(min(i, 1)) // the hour is the first after that
				waits := b.time.asked()
				if last := waits[len(waits)-1]; last > 5*time.Minute || last < 4*time.Minute {
					t.Errorf("after a sign of life it waits %s", last)
				}
			}
			if c.signs >= 0 {
				b.time.over(min(c.signs, 1))
			}
			chat.ends(1)
			got := told(chat.closeAndCompare())
			if want := "command\nresult c1 stopped " + c.want + "\ncommand\nresult c2 ended rye\n[exit 0, T s]\nrequest\nreply end Fine.\nend done"; !strings.HasSuffix(got, want) {
				t.Errorf("got\n%s", got)
			}
			if n := len(b.time.asked()); n != 2+max(c.signs, 0) {
				t.Errorf("it waited %d times", n)
			}
		})
	}
}

func TestCallTimersStop(t *testing.T) {
	for _, cancelFirst := range []bool{false, true} {
		w := &stopwatch{stands: true}
		ctx, cancel := context.WithCancelCause(t.Context())
		within, alive, stop := w.clock().watch(ctx, time.Minute)
		alive()
		late := w.take(0)
		want := context.Canceled
		if cancelFirst {
			want = noAnswerError(time.Second)
			cancel(want)
		}
		stop()
		cancel(nil)
		alive()
		late() // must not start another silence timer
		if !errors.Is(context.Cause(within), want) || len(w.pending()) != 0 {
			t.Errorf("cause %v, want %v, %d timers left", context.Cause(within), want, len(w.pending()))
		}
	}
}

// The stream that brought an answer is still read when the call has returned. A
// timer that fires in that moment finds the call over.
func TestStopLeavesTheContext(t *testing.T) {
	for i, name := range []string{"silence", "the longest call"} {
		w := &stopwatch{stands: true}
		within, _, stop := w.clock().watch(t.Context(), time.Minute)
		late := w.take(i)
		stop()
		late()
		if err := context.Cause(within); err != nil || len(w.pending()) != 0 {
			t.Errorf("%s: %v, %d timers left", name, err, len(w.pending()))
		}
	}
}
