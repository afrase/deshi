package engine

import (
	"bytes"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
)

var overloaded = fake.HTTPError{Status: 529, Body: `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`}

// sameBytes checks that the last requests are one request sent n times.
func (b *bakery) sameBytes(n int) {
	b.t.Helper()
	posts := b.posts()
	if len(posts) < n {
		b.t.Fatalf("%d requests were sent, not %d", len(posts), n)
	}
	posts = posts[len(posts)-n:]
	for _, p := range posts {
		if !bytes.Equal(p.Body, posts[0].Body) {
			b.t.Errorf("another try sent\n%s\nand not\n%s", p.Body, posts[0].Body)
		}
	}
}

func TestAFailedTryIsMadeAgain(t *testing.T) {
	b := newBakery(
		t, nil,
		fake.Reply{fake.Command{Command: "echo x >> ran; cat ran"}},
		overloaded,
		fake.HTTPError{Status: 429, Header: http.Header{"Retry-After-Ms": {"2500"}}, Body: "slow down"},
		fake.Reply{fake.Thinking("Hm"), fake.Text("Half a loa"), fake.Break{}},
		fake.Reply{fake.Text("Half"), fake.Command{Command: "touch never"}, fake.StreamError{Type: "overloaded_error", Message: "Overloaded"}},
		fake.Reply{fake.Text("Baked.")},
	)
	c := b.create()
	c.say("Bake")
	if end := c.ends(1); end.How != "done" {
		t.Errorf("it ended as %+v, %v", end, end.Error)
	}
	b.sameBytes(5)
	waits := b.time.asked()
	if len(waits) != 4 || waits[1] != 2500*time.Millisecond || waits[2] <= 2*time.Second {
		t.Errorf("it waited %s", waits)
	}
	events := c.closeAndCompare()
	want := `turn
input Bake
request
reply tool_use
command
result c1 ended x
[exit 0, T s]
request
void overloaded, again
request
void rate limit, again
request
void broken, again
request
void overloaded, again
request
reply end Baked.
end done`
	if got := told(events); !strings.HasSuffix(got, want) {
		t.Errorf("got\n%s", got)
	}
	// The next try is named with its time, and what a lost one cost.
	voids := 0
	for _, e := range events {
		if v, ok := e.Body.(RequestVoid); ok {
			if wait := v.Again.Sub(e.Time); wait < waits[voids]-time.Second || wait > waits[voids]+time.Second {
				t.Errorf("void %d comes again after %s, not %s", voids+1, wait, waits[voids])
			}
			if (v.Usage != nil) != (voids >= 2) {
				t.Errorf("void %d cost %+v", voids+1, v.Usage)
			}
			voids++
		}
	}
}

func TestTheTriesEnd(t *testing.T) {
	broken := fake.Reply{fake.Text("Half"), fake.Break{}}
	for name, c := range map[string]struct {
		steps []fake.Step
		tries int
		kind  ErrorKind
	}{
		"always overloaded": {slices.Repeat([]fake.Step{overloaded}, 8), 8, KindOverloaded},
		"always broken":     {slices.Repeat([]fake.Step{broken}, 3), 3, KindBroken},
		"come back tomorrow": {
			[]fake.Step{fake.HTTPError{Status: 429, Header: http.Header{"Retry-After": {"86400"}}, Body: "slow down"}}, 1, KindRateLimit,
		},
		"never again": {[]fake.Step{fake.HTTPError{Status: 503, Header: http.Header{"X-Should-Retry": {"false"}}, Body: "no"}}, 1, KindOverloaded},
		"no money":    {[]fake.Step{fake.HTTPError{Status: 429, Body: `{"error":{"code":"insufficient_quota","message":"Pay"}}`}}, 1, KindNoMoney},
		"refused":     {[]fake.Step{fake.HTTPError{Status: 400, Body: "what?"}}, 1, KindRefused},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, c.steps...)
			chat := b.create()
			chat.say("Bake")
			end := chat.ends(1)
			if end.How != "failed" || end.Error == nil || end.Error.Kind != c.kind {
				t.Errorf("it ended as %+v, %v", end, end.Error)
			}
			if name == "come back tomorrow" && end.Error.RetryAfter != 24*time.Hour {
				t.Errorf("the end says to come back after %s", end.Error.RetryAfter)
			}
			b.sameBytes(c.tries)
			if n := len(b.posts()); n != c.tries {
				t.Errorf("%d requests were sent, not %d", n, c.tries)
			}
			chat.closeAndCompare()
		})
	}
}

// Without a network, and then with one again.
func TestTheNetworkIsGone(t *testing.T) {
	gone := 5
	b := newBakery(t, func(c *Config) {
		c.HTTP = &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodPost && gone > 0 {
				gone--
				return nil, errors.New("no such host")
			}
			return http.DefaultTransport.RoundTrip(r)
		})}
	}, fake.Reply{fake.Text("Here.")})
	c := b.create()
	c.say("Are you there?")
	if end := c.ends(1); end.How != "done" {
		t.Errorf("it ended as %+v, %v", end, end.Error)
	}
	if got := script(c.closeAndCompare()); strings.Count(got, "void unreachable, again") != 5 {
		t.Errorf("got\n%s", got)
	}
}

func TestATryInWhichTheComputerSlept(t *testing.T) {
	b := newBakery(t, nil)
	b.server.Add(slices.Repeat([]fake.Step{fake.Reply{fake.Text("Half"), fake.Break{}}}, 4)...)
	b.server.Add(fake.Reply{fake.Text("Here.")})
	b.time.asleep = true
	c := b.create()
	c.say("Are you there?")
	if end := c.ends(1); end.How != "done" {
		t.Errorf("it ended as %+v, %v", end, end.Error)
	}
	if slept(time.Hour, time.Hour-time.Second) || !slept(time.Hour, time.Minute) {
		t.Error("the clocks are compared the wrong way")
	}
	if realClock.slept(time.Now()) {
		t.Error("the computer slept just now")
	}
}

// A command that ends between two tries is told with the next one.
func TestACommandEndsBetweenTwoTries(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Command{Command: server, Wait: 1}}, overloaded, fake.Reply{fake.Text("It ended.")})
	c := b.create()
	b.time.stop()
	c.say("Start the server")
	c.wait("void", func(events []Event) bool { return count[RequestVoid](events, nil) == 1 })
	b.touch("stop")
	c.wait("end of c1", func(events []Event) bool { return endedCommands(events) == 1 })
	b.time.run()
	c.ends(1)
	if got := told(c.closeAndCompare()); !strings.Contains(got, "again\nended c1 ended\ninput <note") {
		t.Errorf("got\n%s", got)
	}
	b.checkPrefixes()
}

// Close ends a turn that waits for its next try.
func TestCloseBetweenTwoTries(t *testing.T) {
	b := newBakery(t, nil, overloaded)
	c := b.create()
	b.time.stop()
	c.say("Bake")
	c.wait("void", func(events []Event) bool { return count[RequestVoid](events, nil) == 1 })
	if got := script(c.closeAndCompare()); !strings.HasSuffix(got, "void overloaded, again\nend "+log.EndInterrupted) {
		t.Errorf("got\n%s", got)
	}
	b.time.run() // too late
	if n := len(b.posts()); n != 1 {
		t.Errorf("%d requests were sent", n)
	}
}
