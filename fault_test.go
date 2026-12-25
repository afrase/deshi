package deshi

import (
	"context"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
)

// A panic beside a turn or in its own goroutine ends the turn. The chat goes
// on with the next message.
func TestAPanicEndsTheTurn(t *testing.T) {
	type faults struct{ request, environment, inFront, inChat bool }
	for name, where := range map[string]faults{
		"in a request":              {request: true},
		"before a command":          {environment: true},
		"while a command runs":      {inFront: true},
		"in the chat's own routine": {inChat: true},
	} {
		t.Run(name, func(t *testing.T) {
			var now faults
			b := newBakery(t, func(c *Config) {
				c.HTTP = &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
					if now.request && r.Method == http.MethodPost {
						panic("the oven, " + r.Header.Get("X-Api-Key"))
					}
					return http.DefaultTransport.RoundTrip(r)
				})}
				asked := 0
				c.Env = func(session string) []string {
					if session != "" {
						asked++
					}
					if now.environment && asked == 2 { // the first is for the request
						panic("the garden")
					}
					return os.Environ()
				}
			})
			if !where.request {
				b.server.Add(fake.Reply{fake.Command{Command: server}, fake.Command{Command: "touch never"}})
			}
			now = where
			c := b.create()
			c.say("Bake")
			if where.inFront || where.inChat {
				c.wait("output", func(events []Event) bool { return count[Output](events, nil) > 0 })
				c.do(func() {
					if where.inChat {
						panic("the shed")
					}
					c.broke(errFault)
				})
			}
			end := c.ends(1)
			if end.How != "failed" || end.Error == nil || end.Error.Kind != KindInternal {
				t.Errorf("it ended as %+v, %v", end, end.Error)
			}
			c.wait("quiet shop", func([]Event) bool { return len(c.Running()) == 0 })
			now = faults{}
			b.server.Add(fake.Reply{fake.Text("Here I am.")})
			c.say("Are you there?")
			if end := c.ends(2); end.How != "done" {
				t.Errorf("then it ended as %+v, %v", end, end.Error)
			}
			c.closeAndCompare()
			if _, err := os.Stat(filepath.Join(b.folder, "never")); err == nil {
				t.Error("the second command ran")
			}
			if diary := b.diary.String(); !strings.Contains(diary, "a fault in a chat") && !where.inFront || strings.Contains(diary, secret) {
				t.Errorf("the log for developers has\n%s", diary)
			}
		})
	}
}

// A fault while a tool server works: what was asked of it may have been done.
func TestAPanicBesideAServer(t *testing.T) {
	for name, asked := range map[string]bool{"before it was asked": false, "after": true} {
		t.Run(name, func(t *testing.T) {
			silence := make(chan struct{})
			b := newBakery(t, nil, fake.Reply{fake.Silence(silence)}, fake.Reply{fake.Text("Here I am.")})
			c := b.create()
			c.say("Bake")
			c.wait("request", func(events []Event) bool { return count[RequestStarted](events, nil) > 0 })
			c.do(func() { // as if that had been the reply
				c.turn.calls = []log.Call{{Call: "c1", Tool: "mcp", Input: []byte(`{}`)}, {Call: "c2", Command: "touch never"}}
				b.must(c.add(log.Reply{Request: c.turn.request, Stop: log.StopToolUse, Calls: c.turn.calls}))
				if asked {
					b.must(c.add(log.Command{Call: "c1", Server: "oven", Tool: "bake"}))
				}
				c.broke(errFault)
			})
			close(silence)
			c.ends(1)
			want := "\nresult c1 not run [not run: the turn failed]\n"
			if asked {
				want = "\ncommand\nresult c1 unknown [cut off by a fault in the program. It may or may not have been done]\n"
			}
			if got := script(c.events()); !strings.Contains(got, want+"result c2 not run [not run: the turn failed]\nend failed") {
				t.Errorf("got\n%s", got)
			}
			c.say("Are you there?")
			if end := c.ends(2); end.How != "done" {
				t.Errorf("then it ended as %+v, %v", end, end.Error)
			}
			c.closeAndCompare()
		})
	}
}

// Where the log can't be written the turn ends, and nothing is lost of what
// the chat needs to go on.
func TestAFailedWriteEndsTheTurn(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Command{Command: server}, fake.Command{Command: "touch never"}}, fake.Reply{fake.Text("Yes.")})
	c := b.create()
	c.say("Start the server")
	c.wait("output", func(events []Event) bool { return count[Output](events, nil) > 0 })
	path := filepath.Join(b.config.Home, "sessions", c.Info().ID)
	c.do(func() { b.must(c.log.Close()) }) // as good as a full disk
	b.must(os.Chmod(filepath.Join(path, "log.jsonl"), 0o400))
	b.touch("stop")

	end := c.ends(1)
	if end.How != "failed" || end.Error == nil || end.Error.Kind != KindNotWritten {
		t.Errorf("it ended as %+v, %v", end, end.Error)
	}
	// Who joins only now is told too.
	late, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for e, err := range c.Events(late, 0) {
		if err != nil {
			t.Fatalf("a late reader: %v", err)
		}
		if _, over := e.Body.(TurnEnded); over {
			break
		}
	}
	if err := c.Send(t.Context(), Prompt{Text: "Hello?"}); err == nil {
		t.Error("a turn started in a chat that can't be written")
	}
	b.must(os.Chmod(filepath.Join(path, "log.jsonl"), 0o600))
	c.say("And now?")
	if end := c.ends(2); end.How != "done" {
		t.Errorf("then it ended as %+v, %v", end, end.Error)
	}
	got := told(c.closeAndCompare())
	want := "result c1 ended ready\n[exit 1, T s]\nresult c2 not run [not run: the turn failed]\nend failed not written: "
	if !strings.Contains(got, want) || !strings.Contains(got, "\nturn\ninput And now?") || strings.Contains(got, "Hello?") {
		t.Errorf("got\n%s", got)
	}
	b.checkPrefixes()
}

// The key goes to the server and nowhere else, also when the server gives it
// back.
func TestTheKeyIsNowhere(t *testing.T) {
	no := fake.HTTPError{Status: 401, Body: `{"error":{"type":"authentication_error","message":"The key ` + secret + ` is not known"}}`}
	b := newBakery(
		t, nil,
		fake.Reply{fake.Command{Command: "env"}}, no, no,
	)
	c := b.create()
	c.say("Bake")
	end := c.ends(1)
	if end.Error == nil || end.Error.Kind != KindKeyRefused || !strings.Contains(end.Error.Message, "is not known") {
		t.Errorf("it ended as %+v, %v", end, end.Error)
	}
	for i, want := range []string{"X-Api-Key", "X-Api-Key", "Authorization"} { // the last after the refusal
		if got := b.posts()[i].Header.Get(want); !strings.HasSuffix(got, secret) {
			t.Errorf("request %d has %q as %s", i+1, got, want)
		}
	}
	if got := script(c.closeAndCompare()) + b.diary.String(); strings.Contains(got, secret) {
		t.Errorf("the key is in\n%s", got)
	}
	err := filepath.WalkDir(b.config.Home, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(path) //nolint:gosec // nobody else is in the test's own folder
		if strings.Contains(string(data), secret) {
			t.Errorf("the key is in %s", path)
		}
		return err
	})
	b.must(err)
}

func TestNoKey(t *testing.T) {
	b := newBakery(t, func(c *Config) { c.Env = func(string) []string { return []string{"OVEN_KEY= "} } })
	connections, err := b.Connections()
	if err != nil || len(connections) != 1 || !connections[0].HasKey {
		t.Fatalf("got %+v, %v", connections, err)
	}
	oven := connections[0]
	oven.Name, oven.KeyEnv = "oven", "OVEN_KEY"
	b.must(b.SaveConnection(oven))
	for name, want := range map[string]string{"oven": "no key: the variable OVEN_KEY is not set"} {
		if _, err := b.Refresh(t.Context(), name); err == nil || err.Error() != want {
			t.Errorf("%s: got %v", name, err)
		}
		s, err := b.Create(t.Context(), b.folder, Options{Connection: name, Model: "baker-1"})
		b.must(err)
		c := b.watch(s)
		c.say("Bake")
		if end := c.ends(1); end.Error == nil || end.Error.Error() != want {
			t.Errorf("%s: the turn ended as %+v, %v", name, end, end.Error)
		}
	}
	if n := len(b.posts()); n != 0 {
		t.Errorf("%d requests were sent", n)
	}
	if err := b.SaveConnection(Connection{Name: "chat", API: APIChat, BaseURL: oven.BaseURL}); err == nil {
		t.Error("an API without an adapter was taken")
	}
}
