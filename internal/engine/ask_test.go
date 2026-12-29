package engine

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
)

const question = "Write a commit message"

// A question sees the chat, and the chat never sees the question.
func TestAsk(t *testing.T) {
	works := fake.Reply{fake.Text("I'll look."), fake.Command{Command: "touch ran"}}
	money := fake.HTTPError{Status: 400, Body: "your limit"}
	large := fake.HTTPError{Status: 413, Body: "too large"}
	message := fake.Reply{fake.Thinking("Hm"), fake.Text(" Bake rye\n")}
	for name, c := range map[string]struct {
		steps    []fake.Step
		want     string
		kind     ErrorKind
		requests int
		usage    bool
	}{
		"at once":                 {[]fake.Step{message}, "Bake rye", "", 1, true},
		"it runs a command":       {[]fake.Step{works, message}, "Bake rye", "", 2, true},
		"it says nothing":         {[]fake.Step{fake.Reply{}, message}, "Bake rye", "", 2, true},
		"and nothing again":       {[]fake.Step{works, fake.Reply{}}, "", KindNoAnswer, 2, true},
		"it refuses":              {[]fake.Step{fake.Reply{fake.Text("I can't."), fake.Refusal}}, "", KindNoAnswer, 1, true},
		"the server is busy":      {[]fake.Step{overloaded, fake.Reply{fake.Text("Ba"), fake.Break{}}, message}, "Bake rye", "", 3, true},
		"it is too large":         {[]fake.Step{large, overloaded, works, message}, "Bake rye", "", 4, true},
		"it is always too large":  {[]fake.Step{large, large}, "", KindTooBig, 2, false},
		"there is no money":       {[]fake.Step{money, money}, "", KindRefused, 2, false},
		"the key was taken away ": {[]fake.Step{fake.HTTPError{Status: 401, Body: "no"}, fake.HTTPError{Status: 401, Body: "no"}}, "", KindKeyRefused, 2, false},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil)
			chat := b.filledChat()
			files, events := chat.files(), len(chat.events())
			sent := len(b.posts())
			b.server.Add(c.steps...)
			answer, err := chat.Ask(t.Context(), question)
			kind := ErrorKind("")
			if e, ok := errors.AsType[*Error](err); ok {
				kind = e.Kind
			}
			if answer.Text != c.want || kind != c.kind || (err != nil) != (c.kind != "") {
				t.Errorf("got %+v, %v", answer, err)
			}
			if (answer.Usage.Output > 0) != c.usage {
				t.Errorf("it took %+v", answer.Usage)
			}
			posts := b.posts()[sent:]
			if len(posts) != c.requests {
				t.Errorf("%d requests were sent", len(posts))
			}
			old, now := blocks(t, b.posts()[sent-1]), blocks(t, posts[0])
			if !slices.Equal(old, now[:len(old)]) || !strings.Contains(now[len(now)-1], question) {
				t.Errorf("it was asked with %q", now)
			}
			for i, p := range posts {
				second := i > 0 && c.requests > 1 && reflect.DeepEqual(c.steps[i-1], works) || name == "it says nothing" && i == 1
				if strings.Contains(string(p.Body), `"tool_choice":{"type":"none"}`) != second {
					t.Errorf("request %d is %s", i+1, p.Body)
				}
				if halved := strings.Contains(string(p.Body), "taken out to save room"); halved != (i > 0 && (reflect.DeepEqual(c.steps[0], large) || reflect.DeepEqual(c.steps[0], money))) {
					t.Errorf("request %d was halved: %v", i+1, halved)
				}
			}
			if _, err := os.Stat(filepath.Join(b.folder, "ran")); err == nil {
				t.Error("the command ran")
			}
			if !reflect.DeepEqual(chat.files(), files) || len(chat.events()) != events {
				t.Error("the chat has changed")
			}
			chat.closeAndCompare()
		})
	}
}

// While a turn runs a question is about all before it. It ends with its
// context and with the chat.
func TestAskInATurn(t *testing.T) { both(t, testAskInATurn) }

func testAskInATurn(t *testing.T, over API) {
	hold := make(chan struct{})
	b := newBakery(t, nil, fake.Reply{fake.Text("Yes.")}, fake.Reply{fake.Text("And"), fake.Silence(hold)}, fake.Reply{fake.Text("Bake rye")})
	b.over(over)
	c := b.create()
	c.say("Bake")
	c.ends(1)
	c.say("Slice")
	c.wait("text", func(events []Event) bool { return count(events, func(x Text) bool { return x.Text == "And" }) > 0 })
	answer, err := c.Ask(t.Context(), question)
	b.must(err)
	if body := string(b.last().Body); answer.Text != "Bake rye" || strings.Contains(body, "Slice") || !strings.Contains(body, "Yes.") {
		t.Errorf("got %+v for %s", answer, body)
	}
	close(hold)
	c.ends(2)

	if _, err := c.Ask(t.Context(), " \n"); err == nil {
		t.Error("nothing was asked, and answered")
	}
	b.time.stop()
	b.askAndEnd(c, func(cancel func()) { cancel() }, context.Canceled)
	b.askAndEnd(c, func(func()) { b.must(c.Close(t.Context())) }, ErrClosed)
	if _, err := c.Ask(t.Context(), question); !errors.Is(err, ErrClosed) {
		t.Errorf("a closed chat: %v", err)
	}
}

// askAndEnd calls end while a question waits for its next try.
func (b *bakery) askAndEnd(c *chat, end func(cancel func()), want error) {
	b.t.Helper()
	b.server.Add(overloaded)
	ctx, cancel := context.WithCancel(b.t.Context())
	defer cancel()
	waits := len(b.time.asked())
	failed := make(chan error, 1)
	go func() {
		_, err := c.Ask(ctx, question)
		failed <- err
	}()
	for len(b.time.asked()) == waits {
		select {
		case err := <-failed:
			b.t.Fatalf("it ended at once: %v", err)
		default:
		}
	}
	end(cancel)
	if err := <-failed; !errors.Is(err, want) {
		b.t.Errorf("got %v, want %v", err, want)
	}
}

func TestAPanicEndsAQuestion(t *testing.T) {
	b := newBakery(t, func(c *Config) {
		c.HTTP = &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodPost {
				panic("the oven, " + r.Header.Get("X-Api-Key"))
			}
			return http.DefaultTransport.RoundTrip(r)
		})}
	})
	c := b.create()
	if _, err := c.Ask(t.Context(), question); !errors.Is(err, errFault) {
		t.Errorf("got %v", err)
	}
	if diary := b.diary.String(); !strings.Contains(diary, "a fault in a chat") || strings.Contains(diary, secret) {
		t.Errorf("the log for developers has\n%s", diary)
	}
}
