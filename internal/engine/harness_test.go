package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/keys"
	"github.com/afrase/deshi/internal/mcp/mcptest"
	"github.com/afrase/deshi/internal/testhome"
)

// secret is a key as a vendor might write one.
const secret = "sk-" + "rye-0123456789abcdef"

func TestMain(m *testing.M) {
	mcptest.Main()
	remove := testhome.Use()
	defer remove()
	m.Run()
}

// bakery is a harness with one connection to the fake server.
type bakery struct {
	*Harness

	t      *testing.T
	server *fake.Server
	folder string // of the chats
	diary  *bytes.Buffer
	time   *stopwatch
	memory *keys.Memory
}

// stopwatch is a clock on which every wait is over at once, or when the test
// says so.
type stopwatch struct {
	mu     sync.Mutex
	waits  []time.Duration // that were asked for
	stands bool
	due    []*alarm
	asleep bool // the computer sleeps in each try
}

func (w *stopwatch) clock() clock {
	return clock{
		after: func(d time.Duration, f func()) timer {
			a := &alarm{w, f}
			a.Reset(d)
			return a
		},
		slept: func(time.Time) bool {
			w.mu.Lock()
			defer w.mu.Unlock()
			return w.asleep
		},
	}
}

type alarm struct {
	w *stopwatch
	f func()
}

func (a *alarm) Stop() bool {
	a.w.mu.Lock()
	defer a.w.mu.Unlock()
	return a.remove()
}

func (a *alarm) remove() bool {
	w := a.w
	i := slices.Index(w.due, a)
	if i < 0 {
		return false
	}
	w.due = slices.Delete(w.due, i, i+1)
	return true
}

func (a *alarm) Reset(d time.Duration) bool {
	w := a.w
	w.mu.Lock()
	defer w.mu.Unlock()
	active := a.remove()
	w.waits = append(w.waits, d)
	if w.stands {
		w.due = append(w.due, a)
	} else {
		go a.f()
	}
	return active
}

func (w *stopwatch) pending() []*alarm {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.due)
}

// stop makes every wait last until run.
func (w *stopwatch) stop() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stands = true
}

// run ends all waits.
func (w *stopwatch) run() {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, a := range w.due {
		go a.f()
	}
	w.due, w.stands = nil, false
}

// over ends one of the waits that stand, counted from the oldest.
func (w *stopwatch) over(i int) { w.take(i)() }

// take lets a test delay a callback that Stop can no longer prevent.
func (w *stopwatch) take(i int) func() {
	w.mu.Lock()
	f := w.due[i].f
	w.due = slices.Delete(w.due, i, i+1)
	w.mu.Unlock()
	return f
}

func (w *stopwatch) asked() []time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.waits)
}

// newBakery starts a server with a script. change may change the config.
func newBakery(t *testing.T, change func(*Config), script ...fake.Step) *bakery {
	t.Helper()
	return bakeryWithKeys(t, &keys.Memory{}, change, script...)
}

func bakeryWithKeys(t *testing.T, memory *keys.Memory, change func(*Config), script ...fake.Step) *bakery {
	t.Helper()
	b := &bakery{t: t, memory: memory, server: fake.New(script...), folder: t.TempDir(), diary: &bytes.Buffer{}, time: &stopwatch{}}
	b.server.SetModels(fake.Model{ID: "baker-1", Window: 200_000, Output: 8000, Adaptive: true, Efforts: []string{"low", "high"}}, fake.Model{ID: "gardener-1"})
	web := httptest.NewServer(b.server)
	t.Cleanup(web.Close)
	c := Config{Home: filepath.Join(t.TempDir(), "home"), Program: "tests", Log: slog.New(slog.NewTextHandler(b.diary, nil))}
	if change != nil {
		change(&c)
	}
	h, err := newHarness(c, memory.Store())
	if err != nil {
		t.Fatal(err)
	}
	h.clock = b.time.clock()
	b.Harness = h
	t.Cleanup(func() {
		// t.Context() is over by now, and Close must not return before the
		// commands have ended.
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := h.Close(ctx); err != nil {
			t.Error(err)
		}
		if v := b.server.Violations(); v != nil {
			t.Errorf("the server found: %q", v)
		}
	})
	b.must(h.SaveConnection(Connection{Name: "work", API: APIMessages, BaseURL: web.URL}))
	b.must(h.SetKey("work", []byte(secret)))
	if models, err := h.Refresh(t.Context(), "work"); err != nil || len(models) != 2 {
		t.Fatalf("got the models %v, %v", models, err)
	}
	return b
}

// both plays a test over each of the APIs.
func both(t *testing.T, play func(t *testing.T, over API)) {
	for _, over := range []API{APIMessages, APIResponses, APIChat} {
		t.Run(string(over), func(t *testing.T) { play(t, over) })
	}
}

// over is the user's choice of the API of the connection. "" is none.
func (b *bakery) over(api API) {
	b.t.Helper()
	b.edit(func(c *Connection) { c.API = api })
}

func (b *bakery) edit(change func(*Connection)) {
	b.t.Helper()
	connections, err := b.Connections()
	b.must(err)
	change(&connections[0])
	b.must(b.SaveConnection(connections[0]))
}

func (b *bakery) must(err error) {
	b.t.Helper()
	if err != nil {
		b.t.Fatal(err)
	}
}

func (b *bakery) create() *chat {
	b.t.Helper()
	s, err := b.Create(b.t.Context(), b.folder, Options{Connection: "work", Model: "baker-1", Effort: "high"})
	b.must(err)
	return b.watch(s)
}

// chat is a session whose events are written down as they come.
type chat struct {
	*Session

	b     *bakery
	mu    sync.Mutex
	came  []Event
	fresh chan struct{} // closed and made anew with each event
	done  chan struct{} // closed when no more come
}

func (b *bakery) watch(s *Session) *chat { return b.watchFrom(s, 0) }

func (b *bakery) watchFrom(s *Session, n int64) *chat {
	c := &chat{Session: s, b: b, fresh: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(c.done)
		for e, err := range s.Events(b.t.Context(), n) {
			if err != nil {
				return
			}
			c.mu.Lock()
			c.came = append(c.came, e)
			close(c.fresh)
			c.fresh = make(chan struct{})
			c.mu.Unlock()
		}
	}()
	return c
}

// events gives what has come so far.
func (c *chat) events() []Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clip(c.came)
}

// wait waits until enough says yes. It may look at more than the events, so it is
// asked again now and then also when none come.
func (c *chat) wait(what string, enough func([]Event) bool) {
	c.b.t.Helper()
	// Only for what hangs: some turns take twelve seconds on their own, and a busy
	// machine makes that much more.
	late := time.After(time.Minute)
	for {
		c.mu.Lock()
		events, fresh := c.came, c.fresh
		c.mu.Unlock()
		if enough(events) {
			return
		}
		select {
		case <-fresh:
		case <-time.After(10 * time.Millisecond):
		case <-late:
			c.b.t.Fatalf("no %s among\n%s", what, script(events))
		}
	}
}

// count says how many events with a body of the type T fit.
func count[T Body](events []Event, fits func(T) bool) int {
	n := 0
	for _, e := range events {
		if b, ok := e.Body.(T); ok && (fits == nil || fits(b)) {
			n++
		}
	}
	return n
}

// ends waits for the end of the turn with that number.
func (c *chat) ends(turn int) TurnEnded {
	c.b.t.Helper()
	var end TurnEnded
	c.wait(fmt.Sprintf("end of turn %d", turn), func(events []Event) bool {
		return count(events, func(e TurnEnded) bool {
			if e.Turn == turn {
				end = e
			}
			return e.Turn == turn
		}) > 0
	})
	return end
}

func (c *chat) say(text string) {
	c.b.t.Helper()
	c.b.must(c.Send(c.b.t.Context(), Prompt{Text: text}))
}

// closeAndCompare closes the chat and checks that what is read back is what
// came live. It gives the logged events.
func (c *chat) closeAndCompare() []Event {
	t := c.b.t
	t.Helper()
	c.b.must(c.Close(t.Context()))
	<-c.done
	var live []Event
	for _, e := range c.events() {
		if e.N > 0 {
			live = append(live, e)
		}
	}
	again, err := c.b.Open(t.Context(), c.Info().ID)
	c.b.must(err)
	var replayed []Event
	for e, err := range again.History(t.Context()) {
		c.b.must(err)
		replayed = append(replayed, e)
	}
	c.b.must(again.Close(t.Context()))
	if !reflect.DeepEqual(replayed, live) {
		t.Fatalf("read back\n%s\nlive\n%s", script(replayed), script(live))
	}
	return live
}

// script writes logged events down, a line to each, without what differs
// from run to run.
func script(events []Event) string {
	var lines []string
	for _, e := range events {
		if e.N == 0 {
			continue
		}
		line := e.Body.event()
		switch b := e.Body.(type) {
		case Input:
			line += " " + strings.Join(append(b.Notes, b.Text), "|")
		case RequestVoid:
			line += " " + string(b.Error.Kind)
			if !b.Again.IsZero() {
				line += ", again"
			}
		case Reply:
			line += " " + b.Stop + " " + b.Text
		case CommandResult:
			line += " " + b.Call + " " + b.How + " " + b.Text
		case CommandEnded:
			line += " " + b.Call + " " + b.How
		case TurnStarted:
			line += " " + b.Cause
		case TurnEnded:
			line += " " + b.How
			if b.Error != nil {
				line += " " + b.Error.Error()
			}
		default:
		}
		lines = append(lines, strings.TrimRight(line, " "))
	}
	return strings.Join(lines, "\n")
}

// blocks gives a request's blocks as the server got them, each with its
// role.
func blocks(t *testing.T, r fake.Request) []string {
	t.Helper()
	if strings.HasPrefix(string(r.Body), `{"model":`) && bytes.Contains(r.Body, []byte(`"messages":[{"role":"system"`)) {
		return chatMessages(t, r.Body)
	}
	var body struct {
		Messages []struct {
			Role    string
			Content []json.RawMessage
		}
		Input []json.RawMessage // of the other API, where not all is a message
	}
	if err := json.Unmarshal(r.Body, &body); err != nil {
		t.Fatal(err)
	}
	var all []string
	for _, m := range body.Messages {
		for _, raw := range m.Content {
			all = append(all, m.Role+" "+string(raw))
		}
	}
	for _, raw := range body.Input {
		var item struct {
			Type, Role string
			Content    []json.RawMessage
		}
		if err := json.Unmarshal(raw, &item); err != nil {
			t.Fatal(err)
		}
		if item.Role != "user" {
			all = append(all, string(raw))
			continue
		}
		for _, part := range item.Content {
			all = append(all, item.Role+" "+string(part))
		}
	}
	return all
}

// chatMessages is blocks for Chat Completions. A message of the user is one text
// there, with the addresses of its images in it, so that more words at its end are
// just that.
func chatMessages(t *testing.T, request []byte) []string {
	t.Helper()
	var body struct{ Messages []json.RawMessage }
	if err := json.Unmarshal(request, &body); err != nil {
		t.Fatal(err)
	}
	var all []string
	for _, raw := range body.Messages {
		var m struct {
			Role    string
			Content json.RawMessage
		}
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		if m.Role != "user" {
			all = append(all, string(raw))
			continue
		}
		var text string
		if json.Unmarshal(m.Content, &text) != nil {
			var parts []struct {
				Text  string
				Image struct{ URL string } `json:"image_url"`
			}
			if err := json.Unmarshal(m.Content, &parts); err != nil {
				t.Fatal(err)
			}
			var texts []string
			for _, p := range parts {
				texts = append(texts, p.Text+p.Image.URL)
			}
			text = strings.Join(texts, "\n\n")
		}
		all = append(all, "user "+text)
	}
	return all
}

// goesOn says whether a request's blocks begin with those of an earlier one. The
// last of those may have become longer.
func goesOn(before, now []string) bool {
	n := len(before)
	if n == 0 {
		return true
	}
	return n <= len(now) && slices.Equal(before[:n-1], now[:n-1]) && strings.HasPrefix(now[n-1], before[n-1])
}

// posts gives the requests for a reply.
func (b *bakery) posts() []fake.Request {
	var posts []fake.Request
	for _, r := range b.server.Requests() {
		if len(r.Body) > 0 {
			posts = append(posts, r)
		}
	}
	return posts
}

// checkPrefixes checks that each request goes on from the one before.
func (b *bakery) checkPrefixes() {
	b.t.Helper()
	b.checkPrefixesBut()
}

// checkPrefixesBut is that for a chat of which some requests may change what
// was sent before, and have to.
func (b *bakery) checkPrefixesBut(changed ...int) {
	b.t.Helper()
	if got := b.server.Changed(); !slices.Equal(got, changed) {
		b.t.Errorf("the requests %v change what was sent before, not %v", got, changed)
		for i, r := range b.posts() {
			b.t.Logf("%d: %s", i+1, r.Body)
		}
	}
}

// roundTripper is an http.RoundTripper.
type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
