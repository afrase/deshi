package engine

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

const twoTries = "request\nvoid refused, again\nrequest\n"

// An effort that the server never listed and doesn't take is left out, and the
// chat goes on without it. It is said once, in a fork as well.
func TestAnEffortIsRefused(t *testing.T) { both(t, testAnEffortIsRefused) }

func testAnEffortIsRefused(t *testing.T, over API) {
	b := newBakery(t, nil, fake.Reply{fake.Command{Command: "echo rye"}}, fake.Reply{fake.Text("Baked.")}, fake.Reply{fake.Text("Again.")})
	b.over(over)
	b.silent(fake.Model{Adaptive: true})
	c := b.createSilent("max")
	c.say("Bake")
	if end := c.ends(1); end.How != "done" {
		t.Errorf("it ended as %+v, %v", end, end.Error)
	}
	if got := b.efforts(); got != "max|-|-" {
		t.Errorf("the requests had %q", got)
	}
	if o := c.Options(); o.Effort != "" {
		t.Errorf("picked is %+v", o)
	}
	for range 2 {
		b.must(c.SetOptions(t.Context(), c.Options()))
	}
	want := twoTries + "options\nreply tool_use\ncommand\nresult c1 ended rye\n[exit 0, T s]\nrequest\nreply end Baked.\nend done"
	if got := told(c.closeAndCompare()); !strings.HasSuffix(got, want) {
		t.Errorf("got\n%s", got)
	}
	s, err := b.Open(t.Context(), c.id)
	b.must(err)
	c = b.watch(s)
	for name, chat := range map[string]*chat{"the chat": c, "a fork": c.fork(0, "")} {
		if got := refusedEfforts(chat.history()); got != "max" {
			t.Errorf("%s says that these were refused: %q", name, got)
		}
		if o := chat.Options(); o.Effort != "" || o.Model != "loaf" {
			t.Errorf("in %s %+v is picked", name, o)
		}
	}
	// Who goes back to before all that keeps the server's default.
	c.rewind(find(t, c.history(), says("Bake")))
	c.asks("Bake")
	if got := b.efforts(); got != "max|-|-|-" {
		t.Errorf("after a rewind the requests had %q", got)
	}
}

// What the server has listed is not doubted unless it is refused by name. A list
// can be wrong, or right for another API.
func TestAnEffortThatIsListed(t *testing.T) {
	refusal := func(words string) fake.Step {
		return fake.HTTPError{Status: 400, Body: `{"error":{"message":"` + words + `"}}`}
	}
	b := newBakery(t, nil, refusal("no"), refusal("output_config.effort: no"), fake.Reply{fake.Text("Baked.")})
	c := b.create()
	c.say("Bake")
	if end := c.ends(1); end.Error == nil || end.Error.Kind != KindRefused {
		t.Errorf("it ended as %+v", end)
	}
	c.say("Bake")
	if end := c.ends(2); end.How != "done" {
		t.Errorf("it ended as %+v, %v", end, end.Error)
	}
	if got := b.efforts(); got != "high|high|low" {
		t.Errorf("the requests had %q", got)
	}
	models, err := b.Models("work")
	b.must(err)
	if i := slices.IndexFunc(models, func(m Model) bool { return m.ID == "baker-1" }); !slices.Equal(models[i].Efforts, []string{"low"}) {
		t.Errorf("then it is %+v", models[i])
	}
}

// A server that names its levels in a refusal has told them, and they are known
// from then on.
func TestARefusalNamesTheEfforts(t *testing.T) { both(t, testARefusalNamesTheEfforts) }

func testARefusalNamesTheEfforts(t *testing.T, over API) {
	refusal := `{"error":{"message":"output_config.effort: Input should be 'low', 'mid' or 'high'","type":"invalid_request_error"}}`
	b := newBakery(t, nil, fake.Reply{fake.Text("Baked.")})
	b.over(over)
	b.silent(fake.Model{Adaptive: true, Efforts: []string{"low", "high"}, Refuses: fake.HTTPError{Status: 400, Body: refusal}})
	c := b.createSilent("max")
	c.say("Bake")
	c.ends(1)
	want := []string{"low", "mid", "high"}
	if m := b.loaf(); !slices.Equal(m.Efforts, want) || m.EffortsFrom != FromRefusal {
		t.Errorf("then it is %+v", m)
	}
	var named []string
	for _, e := range c.closeAndCompare() {
		if o, ok := e.Body.(OptionsChanged); ok && o.Refused == "max" {
			named = o.Named
		}
	}
	if !slices.Equal(named, want) {
		t.Errorf("the chat says that these were named: %q", named)
	}
}

// Not every server calls it an effort. The levels that it names count all the same,
// and the fields that were not wrong stay.
func TestAnEffortByAnotherName(t *testing.T) { both(t, testAnEffortByAnotherName) }

func testAnEffortByAnotherName(t *testing.T, over API) {
	for message, want := range map[string][]string{
		`invalid reasoning value: "max" (must be "low", "medium", "high", "ultra", or "none")`: {"low", "medium", "high", "ultra", "none"},
		`think value "max" is not supported for this model`:                                    nil,
	} {
		body, err := json.Marshal(map[string]any{"error": map[string]any{"message": message, "type": "invalid_request_error", "param": nil, "code": nil}})
		if err != nil {
			t.Fatal(err)
		}
		b := newBakery(t, nil, fake.Reply{fake.Text("Baked.")})
		b.over(over)
		b.silent(fake.Model{Adaptive: true, Efforts: want, Refuses: fake.HTTPError{Status: 400, Body: string(body)}})
		c := b.createSilent("max")
		c.asks("Bake")
		sent := "max|-"
		if want != nil {
			sent = "max|high"
		}
		if got := b.efforts(); got != sent {
			t.Errorf("%s: the requests had %s", message, got)
		}
		if m := b.loaf(); !slices.Equal(m.Efforts, want) {
			t.Errorf("%s: then it is %+v", message, m)
		}
		if _, o, _ := view.Picked(readLog(t, c.dir)); o.Without != nil || o.Refused != "max" {
			t.Errorf("%s: the chat has the options %+v", message, o)
		}
		c.closeAndCompare()
	}
}

// A try without a field is a try like any other: it has the same bytes again,
// and Stop, Close and a crash find the chat as it was.
func TestStopInASmallerRequest(t *testing.T) { both(t, testStopInASmallerRequest) }

func testStopInASmallerRequest(t *testing.T, over API) {
	no := fake.HTTPError{Status: 400, Body: "no such effort"}
	for name, c := range map[string]struct {
		reply fake.Reply
		text  string
		want  string // before the end
		again string // the efforts of all requests, with the next turn's
	}{
		"with text":    {fake.Reply{fake.Text("On it"), fake.Silence(nil)}, "On it", twoTries + "options\nreply  On it", "high|-|-|-"},
		"without text": {fake.Reply{fake.Thinking("Hm, rye"), fake.Silence(nil)}, "", twoTries + "reply", "high|-|-|high"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, no, overloaded, c.reply, fake.Reply{fake.Text("Yes.")})
			b.over(over)
			b.silent(fake.Model{Adaptive: true, Efforts: []string{"high"}})
			chat := b.createSilent("high")
			chat.say("Bake")
			// An event comes before its request is out, so the server is asked.
			for end := time.Now().Add(10 * time.Second); len(b.posts()) < 3; time.Sleep(time.Millisecond) {
				if time.Now().After(end) {
					t.Fatalf("the requests had %q", b.efforts())
				}
			}
			chat.wait("text", func(events []Event) bool { return count[Text](events, nil) > 0 || c.text == "" })
			b.sameBytes(2)
			chat.stops()
			chat.say("Are you there?")
			chat.ends(2)
			got := strings.Replace(told(chat.closeAndCompare()), "void overloaded, again\nrequest\n", "", 1)
			if !strings.Contains(got, c.want+"\nend stopped\nturn\n") {
				t.Errorf("got\n%s", got)
			}
			if got := b.efforts(); got != c.again {
				t.Errorf("the requests had %q", got)
			}
		})
	}
}

// Wherever a crash falls, the next turn works.
func TestACrashInASmallerRequest(t *testing.T) {
	picked := log.Options{Connection: "work", API: "messages", Model: "loaf", Effort: "max"}
	without := picked
	without.Effort, without.Refused = "", "max"
	tries := []log.Body{log.Turn{Turn: 1}, log.Input{Text: "Bake"}, log.Request{Bytes: 9}, log.Void{Request: 6, Error: log.Error{Kind: "refused"}}}
	for name, c := range map[string]struct {
		bodies []log.Body
		want   string // the efforts of the requests after it
	}{
		"after the void":    {nil, "max|-"},
		"in the request":    {[]log.Body{log.Request{Bytes: 7}}, "max|-"},
		"after the options": {[]log.Body{log.Request{Bytes: 7}, without}, "-"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, fake.Reply{fake.Text("Baked.")})
			b.silent(fake.Model{Adaptive: true})
			connections, err := b.Connections()
			b.must(err)
			for _, o := range []*log.Options{&picked, &without} {
				o.URL = connections[0].BaseURL
			}
			bodies := []log.Body{picked}
			for _, body := range slices.Concat(tries, c.bodies) {
				if o, ok := body.(log.Options); ok {
					o.URL = picked.URL
					body = o
				}
				bodies = append(bodies, body)
			}
			chat := b.written(bodies...)
			b.must(chat.Continue(t.Context()))
			if end := chat.ends(2); end.How != "done" {
				t.Errorf("it ended as %+v, %v", end, end.Error)
			}
			if got := b.efforts(); got != c.want {
				t.Errorf("the requests had %q", got)
			}
			if got := refusedEfforts(chat.closeAndCompare()); got != "max" {
				t.Errorf("the chat says that these were refused: %q", got)
			}
		})
	}
}

// The request for a summary has the fields too.
func TestAnEffortIsRefusedInACompaction(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Text("Baked.")}, fake.Reply{fake.Text("The user bakes.")})
	b.silent(fake.Model{Adaptive: true, Efforts: []string{"low"}})
	c := b.createSilent("low")
	c.say("Bake")
	c.ends(1)
	b.must(c.SetOptions(t.Context(), Options{Connection: "work", Model: "loaf", Effort: "max"}))
	c.compact("", false)
	if end := c.ends(2); end.How != "done" {
		t.Errorf("it ended as %+v, %v", end, end.Error)
	}
	if got := script(c.closeAndCompare()); !strings.HasSuffix(got, "turn compact\n"+twoTries+"options\ncompact\nend done") {
		t.Errorf("got\n%s", got)
	}
}

// A question goes the same way and leaves no trace.
func TestAskWithoutAnEffort(t *testing.T) {
	broken := fake.HTTPError{Status: 500, Body: "oh"}
	for name, c := range map[string]struct {
		refuses fake.Step
		most    int
	}{
		"by name": {nil, 2},
		"a guess": {fake.HTTPError{Status: http.StatusUnprocessableEntity, Body: "what?"}, 3},
		"500":     {broken, 10},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, fake.Reply{fake.Text("Baked.")})
			b.silent(fake.Model{Adaptive: true, Efforts: []string{"low"}, Refuses: c.refuses})
			chat := b.createSilent("low")
			chat.say("Bake")
			chat.ends(1)
			b.must(chat.SetOptions(t.Context(), Options{Connection: "work", Model: "loaf", Effort: "max"}))
			events, sent := len(chat.history()), len(b.posts())
			b.server.Add(fake.Reply{fake.Command{Command: "ls"}}, fake.Reply{fake.Text("Bake rye")})
			answer, err := chat.Ask(t.Context(), question)
			if err != nil || answer.Text != "Bake rye" {
				t.Errorf("got %+v, %v", answer, err)
			}
			if n := len(b.posts()) - sent - 1; n > c.most {
				t.Errorf("it took %d requests", n)
			}
			if len(chat.history()) != events || chat.Options().Effort != "max" {
				t.Error("the chat has changed")
			}
			// Nothing was learned of it.
			b.must(chat.SetOptions(t.Context(), Options{Connection: "work", Model: "loaf", Effort: "max"}))
			chat.closeAndCompare()
		})
	}
}

// Another effort says nothing against thinking that the server has taken back
// before. If it is refused, the chat goes on thinking.
func TestAnotherEffortKeepsTheThinking(t *testing.T) {
	thinks := fake.Reply{fake.Thinking("Hm"), fake.Text("Baked.")}
	b, g := gated(t, thinks, thinks, thinks, thinks)
	c := b.createSilent("high")
	c.say("Bake")
	c.ends(1)
	c.say("Bake more")
	c.ends(2)
	b.must(c.SetOptions(t.Context(), Options{Connection: "work", Model: "loaf", Effort: "max"}))
	g.set(refuses(400, "Bad request", "E"))
	c.say("Slice it")
	c.ends(3)
	c.say("Wrap it")
	c.ends(4)
	if got, want := g.requests(), "TEs 400 | 2 x Ts ok"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if n := count[Shrunk](c.closeAndCompare(), nil); n != 0 {
		t.Error("the thinking was taken out")
	}
}

// A refused effort is known before the record that says so: whoever reads that
// asks for the model's efforts at once. Here it can't be written at all.
func TestARefusedEffortIsKnownFirst(t *testing.T) {
	b, g := gated(t, fake.Reply{fake.Text("Baked.")})
	c := b.createSilent("max")
	file := filepath.Join(c.dir, "log.jsonl")
	g.set(func(what string, _ int) (int, string) {
		if strings.Contains(what, "E") {
			return 400, "no effort"
		}
		var closed error
		c.do(func() { closed = c.log.Close() })
		if err := errors.Join(closed, os.Chmod(file, 0o400)); err != nil {
			t.Error(err)
		}
		return 0, ""
	})
	c.say("Bake")
	if end := c.ends(1); end.Error == nil || end.Error.Kind != KindNotWritten {
		t.Errorf("it ended as %+v, %v", end, end.Error)
	}
	b.must(os.Chmod(file, 0o600))
	conn, err := b.connections.Get("work")
	b.must(err)
	l, err := b.connections.Listing(conn)
	b.must(err)
	if found := l.Found["loaf"][APIMessages]; !slices.Equal(found.Refused, []string{"max"}) {
		t.Errorf("then it knows %+v", found)
	}
}
