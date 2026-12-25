package deshi

import (
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
)

// all is what the silent model "loaf" may be asked for.
var all = fake.Model{Adaptive: true, Efforts: []string{"low", "medium", "high", "xhigh", "max"}}

// fields says for each request which of the two fields it had: T for thinking,
// E for an effort.
func (b *bakery) fields() string {
	efforts := strings.Split(b.efforts(), "|")
	for i, r := range b.posts() {
		if efforts[i] = strings.Repeat("E", min(1, len(strings.Trim(efforts[i], "-")))); strings.Contains(string(r.Body), `"thinking":{"type":"adaptive"`) {
			efforts[i] = "T" + efforts[i]
		}
		if efforts[i] == "" {
			efforts[i] = "-"
		}
	}
	return strings.Join(efforts, "|")
}

// loaf gives what is known of the silent model.
func (b *bakery) loaf() Model {
	b.t.Helper()
	models, err := b.Models("work")
	b.must(err)
	i := slices.IndexFunc(models, func(m Model) bool { return m.ID == "loaf" })
	return models[i]
}

// A model of which the server's list has only the name is asked for thinking
// and may be given any effort. What it doesn't take is left out, whatever the
// server says to it.
func TestASilentModel(t *testing.T) {
	names := func(message string) fake.Step {
		return fake.HTTPError{Status: 400, Body: `{"type":"error","error":{"type":"invalid_request_error","message":"` + message + `"}}`}
	}
	answers := func(status int) fake.Step { return fake.HTTPError{Status: status, Body: "what?"} }
	noThinking := fake.Model{Efforts: all.Efforts}
	with := func(m fake.Model, refuses fake.Step) fake.Model {
		m.Refuses = refuses
		return m
	}
	again := func(fields string, n int) string { return strings.Repeat(fields+"|", n) }
	for name, c := range map[string]struct {
		model   fake.Model
		want    string // the fields of all requests
		refused string // the effort that the chat says was refused
		doubt   bool   // both had to go, so nobody knows whether thinking was wrong
	}{
		"it takes all":                  {all, "TE", "", false},
		"no thinking":                   {noThinking, "TE|E", "", false},
		"no effort":                     {fake.Model{Adaptive: true}, "TE|T", "max", false},
		"neither":                       {fake.Model{}, "TE|E|-", "max", false},
		"both named at once":            {with(fake.Model{}, names("thinking, output_config: unknown fields")), "TE|E|-", "max", false},
		"in odd words":                  {with(noThinking, names("Extra inputs are not permitted")), "TE|E", "", false},
		"the effort, in odd words":      {with(fake.Model{Adaptive: true}, names("Extra inputs are not permitted")), "TE|E|-", "max", true},
		"422":                           {with(noThinking, answers(422)), "TE|E", "", false},
		"404":                           {with(noThinking, answers(404)), "TE|E", "", false},
		"404, both":                     {with(fake.Model{}, answers(404)), "TE|E|-", "max", true},
		"500":                           {with(noThinking, answers(500)), again("TE", 8) + "E", "", false},
		"500, both":                     {with(fake.Model{}, answers(500)), again("TE", 8) + "E|-", "max", true},
		"200 with an error in it":       {with(noThinking, fake.Reply{fake.StreamError{Type: "odd_error", Message: "Hm"}}), "TE|TE|TE|E", "", false},
		"200 with a known error in it":  {with(noThinking, fake.Reply{fake.StreamError{Type: "invalid_request_error", Message: "Hm"}}), "TE|E", "", false},
		"200 and the connection breaks": {with(noThinking, fake.Reply{fake.Break{}}), "TE|TE|TE|E", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, fake.Reply{fake.Thinking("Hm"), fake.Text("Baked.")}, fake.Reply{fake.Text("Again.")}, fake.Reply{fake.Text("Sliced.")})
			b.silent(c.model)
			if m := b.loaf(); m.Adaptive != nil || m.Listed || !slices.Equal(m.Efforts, all.Efforts) {
				t.Errorf("before all it is %+v", m)
			}
			chat := b.createSilent("max")
			chat.say("Bake")
			if end := chat.ends(1); end.How != "done" {
				t.Fatalf("it ended as %+v, %v", end, end.Error)
			}
			if got := b.fields(); got != c.want {
				t.Errorf("the requests had %q", got)
			}
			// The next turn and the next chat know it.
			last := c.want[strings.LastIndex(c.want, "|")+1:]
			chat.say("Once more")
			chat.ends(2)
			thinks := strings.Contains(last, "T") || c.doubt
			m := b.loaf()
			if (m.Adaptive == nil) != thinks || m.Adaptive != nil && *m.Adaptive || slices.Contains(m.Efforts, "max") != (c.refused == "") || len(m.Efforts) < 4 {
				t.Errorf("then it is %+v", m)
			}
			effort := "max"
			if c.refused != "" {
				effort = "low"
				b.must(chat.SetOptions(t.Context(), Options{Connection: "work", Model: "loaf"}))
			}
			other := b.createSilent(effort)
			if o, _ := lastOptions(readLog(t, other.dir)); o.Adaptive != thinks || o.Unsure != thinks || o.Efforts != nil {
				t.Errorf("another chat has the options %+v", o)
			}
			if got := b.fields(); got != c.want+"|"+last {
				t.Errorf("then the requests had %q", got)
			}
			if got := refusedEfforts(chat.closeAndCompare()); got != c.refused {
				t.Errorf("the chat says that these were refused: %q", got)
			}
			// Whoever asks for the list again wants to know it anew.
			if _, err := b.Refresh(t.Context(), "work"); err != nil {
				t.Error(err)
			}
			if m := b.loaf(); m.Adaptive != nil || !slices.Equal(m.Efforts, all.Efforts) {
				t.Errorf("after Refresh it is %+v", m)
			}
		})
	}
}

// What has nothing to do with a field changes none, and nothing is learned
// from it.
func TestASilentModelKeepsItsFields(t *testing.T) {
	money := fake.HTTPError{Status: 400, Body: `{"error":{"message":"You have reached your limit"}}`}
	oh := fake.HTTPError{Status: 500, Body: "oh"}
	later := fake.HTTPError{Status: 500, Header: http.Header{"Retry-After": {"300"}}, Body: "oh"}
	for name, c := range map[string]struct {
		steps []fake.Step
		want  string
		kind  ErrorKind // that the turn ended with; "" is done
	}{
		"one 500":              {[]fake.Step{oh, fake.Reply{fake.Text("Baked.")}}, "TE|TE", ""},
		"money":                {[]fake.Step{money, money, money}, "TE|E|-", KindRefused},
		"no such model":        {slices.Repeat([]fake.Step{fake.HTTPError{Status: 404, Body: "who?"}}, 3), "TE|E|-", KindNotFound},
		"the key":              {[]fake.Step{fake.HTTPError{Status: 401, Body: "thinking"}}, "TE", KindKeyRefused},
		"no more money":        {[]fake.Step{fake.HTTPError{Status: 402, Body: "effort"}}, "TE", KindNoMoney},
		"overloaded":           {slices.Repeat([]fake.Step{overloaded}, 8), "TE|TE|TE|TE|TE|TE|TE|TE", KindOverloaded},
		"it broke in a word":   {slices.Repeat([]fake.Step{fake.Reply{fake.Text("Ba"), fake.Break{}}}, 3), "TE|TE|TE", KindBroken},
		"an error in a word":   {[]fake.Step{fake.Reply{fake.Text("Ba"), fake.StreamError{Type: "invalid_request_error", Message: "Hm"}}}, "TE", KindRefused},
		"it broke before one":  {append(slices.Repeat([]fake.Step{fake.Reply{fake.Text("Ba"), fake.Break{}}}, 2), fake.Reply{fake.Break{}}), "TE|TE|TE", KindBroken},
		"a refusal after one":  {[]fake.Step{fake.Reply{fake.Text("Ba"), fake.Break{}}, money}, "TE|TE", KindRefused},
		"come back later":      {[]fake.Step{oh, later}, "TE|TE", KindServerError},
		"a guess, then a wait": {[]fake.Step{money, overloaded, money, money}, "TE|E|E|-", KindRefused},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, c.steps...)
			b.silent(all)
			chat := b.createSilent("max")
			before := readLog(t, chat.dir)
			chat.say("Bake")
			end := chat.ends(1)
			if (end.How == "done") != (c.kind == "") || end.Error != nil && end.Error.Kind != c.kind {
				t.Errorf("it ended as %+v, %v", end, end.Error)
			}
			if name == "money" && !strings.Contains(end.Error.Message, "your limit") {
				t.Errorf("it ended with %v", end.Error)
			}
			if got := b.fields(); got != c.want {
				t.Errorf("the requests had %q", got)
			}
			if m := b.loaf(); m.Adaptive != nil || !slices.Equal(m.Efforts, all.Efforts) {
				t.Errorf("it learned %+v", m)
			}
			was, _ := lastOptions(before)
			if now, _ := lastOptions(readLog(t, chat.dir)); !reflect.DeepEqual(now, was) {
				t.Errorf("the options are %+v, and were %+v", now, was)
			}
		})
	}
}

// A chat too long for the model it moves to, which may take no thinking
// either.
func TestASilentModelAndALongChat(t *testing.T) {
	for name, c := range map[string]struct {
		model fake.Model
		want  string
	}{
		"only too long":            {all, "TE|E|-|TE"},
		"and it takes no thinking": {fake.Model{Efforts: all.Efforts}, "TE|E|-|E"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil)
			b.silent(c.model)
			chat := b.filledChat()
			sent := len(b.posts())
			b.must(chat.SetOptions(t.Context(), Options{Connection: "work", Model: "loaf", Effort: "max"}))
			b.server.SetLimits(fake.Limits{Tokens: 3000})
			b.server.Add(fake.Reply{fake.Text("Yes.")})
			chat.say("Are you there?")
			if end := chat.ends(7); end.How != "done" {
				t.Errorf("it ended as %+v, %v", end, end.Error)
			}
			if got := strings.Join(strings.Split(b.fields(), "|")[sent:], "|"); got != c.want {
				t.Errorf("the requests had %q", got)
			}
			if m := b.loaf(); m.Adaptive != nil { // the size may have been the reason
				t.Errorf("it learned %+v", m)
			}
			events := chat.closeAndCompare()
			if n := count(events, func(s Shrunk) bool { return s.Outputs > 0 }); n != 1 {
				t.Errorf("it was halved %d times", n)
			}
			if got := refusedEfforts(events); got != "" {
				t.Errorf("the chat says that these were refused: %q", got)
			}
		})
	}
}

// A gateway may give thinking that it doesn't take back. Then both go: the
// field, and the thinking of the chat so far.
func TestThinkingIsRefusedOnItsWayBack(t *testing.T) {
	for name, words := range map[string]string{
		"by name": "messages.1.content.0: Invalid `signature` in `thinking` block", "in odd words": "what?",
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(
				t, nil, fake.Reply{fake.Thinking("Hm"), fake.Command{Command: "echo rye"}}, fake.HTTPError{Status: 400, Body: words},
				fake.Reply{fake.Text("Baked.")}, fake.Reply{fake.Text("Again.")},
			)
			b.silent(all)
			c := b.createSilent("max")
			c.say("Bake")
			if end := c.ends(1); end.How != "done" {
				t.Errorf("it ended as %+v, %v", end, end.Error)
			}
			c.say("Once more")
			c.ends(2)
			if got := b.fields(); got != "TE|TE|E|E" {
				t.Errorf("the requests had %q", got)
			}
			for i, p := range b.posts() {
				if strings.Contains(string(p.Body), `"signature"`) != (i == 1) {
					t.Errorf("request %d is %s", i+1, p.Body)
				}
			}
			events := c.closeAndCompare()
			if got := told(events); !strings.Contains(got, "\n"+twoTries+"options\nshrink\nreply end Baked.\nend done\nturn\n") {
				t.Errorf("got\n%s", got)
			}
			for _, e := range events {
				if s, ok := e.Body.(Shrunk); ok && (s.Why != "400" || s.Before <= s.After || s.After == 0 || s.Images+s.Outputs != 0) {
					t.Errorf("the event is %+v", s)
				}
			}
			if m := b.loaf(); m.Adaptive == nil || *m.Adaptive {
				t.Errorf("it learned %+v", m)
			}
		})
	}
}

// A question on top of such a chat finds the same way, and leaves no trace.
func TestAskWithoutTheThinking(t *testing.T) {
	b := newBakery(
		t, nil, fake.Reply{fake.Thinking("Hm"), fake.Text("Baked.")}, fake.HTTPError{Status: 400, Body: "Invalid signature in thinking"},
		fake.Reply{fake.Command{Command: "ls"}}, fake.Reply{fake.Text("Bake rye")},
	)
	b.silent(all)
	c := b.createSilent("max")
	c.say("Bake")
	c.ends(1)
	files := c.files()
	if answer, err := c.Ask(t.Context(), question); err != nil || answer.Text != "Bake rye" {
		t.Errorf("got %+v, %v", answer, err)
	}
	if got := b.fields(); got != "TE|TE|E|E" {
		t.Errorf("the requests had %q", got)
	}
	for i, p := range b.posts() {
		if strings.Contains(string(p.Body), `"signature"`) != (i == 1) {
			t.Errorf("request %d is %s", i+1, p.Body)
		}
	}
	if m := b.loaf(); m.Adaptive != nil || !reflect.DeepEqual(c.files(), files) {
		t.Errorf("the chat has changed, or it learned %+v", m)
	}
}

// A question keeps its fields too if the server wants to be asked later, or has
// begun to answer.
func TestAskKeepsItsFields(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Text("Baked.")})
	b.silent(all)
	c := b.createSilent("max")
	c.say("Bake")
	c.ends(1)
	b.must(c.SetOptions(t.Context(), Options{Connection: "work", Model: "loaf", Effort: "low"}))
	b.server.Add(fake.HTTPError{Status: 500, Header: http.Header{"Retry-After": {"300"}}, Body: "oh"})
	if _, err := c.Ask(t.Context(), question); err == nil || b.fields() != "TE|TE" {
		t.Errorf("the requests had %q, and the error is %v", b.fields(), err)
	}
	half := fake.Reply{fake.Text("Ry"), fake.Break{}}
	b.server.Add(half, half, fake.Reply{fake.Break{}})
	_, err := c.Ask(t.Context(), question)
	if e, ok := errors.AsType[*Error](err); !ok || e.Kind != KindBroken {
		t.Errorf("got %v", err)
	}
	if got := b.fields(); got != "TE|TE|TE|TE|TE" {
		t.Errorf("the requests had %q", got)
	}
}

// What the server has taken once is not doubted later. A refusal is then for
// halving, as with any other model.
func TestWhatIsProvenStays(t *testing.T) {
	b := newBakery(t, nil)
	b.silent(all)
	c := b.fill(b.createSilent("max"))
	sent := len(b.posts())
	b.server.Add(fake.HTTPError{Status: 400, Body: "thinking: too much effort"}, fake.Reply{fake.Text("Yes.")})
	c.say("Are you there?")
	if end := c.ends(7); end.How != "done" {
		t.Errorf("it ended as %+v, %v", end, end.Error)
	}
	if got := strings.Split(b.fields(), "|")[sent:]; !slices.Equal(got, []string{"TE", "TE"}) {
		t.Errorf("the requests had %q", got)
	}
	if got := told(c.closeAndCompare()); !strings.HasSuffix(got, twoTries+"shrink\nreply end Yes.\nend done") {
		t.Errorf("got\n%s", got)
	}
}

// Two chats that are asked at the same time both find it out, and it is known
// once.
func TestTwoChatsWithASilentModel(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Text("Yes.")}, fake.Reply{fake.Text("Yes.")})
	b.silent(fake.Model{})
	chats := []*chat{b.createSilent("max"), b.createSilent("max")}
	for _, c := range chats {
		c.say("Bake")
	}
	for _, c := range chats {
		if end := c.ends(1); end.How != "done" {
			t.Errorf("it ended as %+v, %v", end, end.Error)
		}
		if o := c.Options(); o.Effort != "" {
			t.Errorf("picked is %+v", o)
		}
	}
	if n := len(b.posts()); n != 6 {
		t.Errorf("%d requests were sent", n)
	}
	if m := b.loaf(); !slices.Equal(m.Efforts, []string{"low", "medium", "high", "xhigh"}) || *m.Adaptive {
		t.Errorf("it learned %+v", m)
	}
}

// Where the user has set thinking, or the server is the vendor's own, a model
// is asked for no more than its list says.
func TestWhereThinkingIsNotTried(t *testing.T) {
	b := newBakery(t, nil)
	b.silent(all)
	connections, err := b.Connections()
	b.must(err)
	oven := connections[0].BaseURL
	for name, c := range map[string]struct {
		url, extra string
		want       bool
	}{
		"any server":       {oven, "", true},
		"another setting":  {oven, `{"metadata":null}`, true},
		"thinking is set":  {oven, `{"thinking":{"type":"disabled"}}`, false},
		"it is taken away": {oven, `{"thinking":null}`, false},
		"the vendor's own": {"", "", false},
		"and written out":  {"https://api.anthropic.com/", "", false},
	} {
		b.must(b.SaveConnection(Connection{Name: "shed", API: APIMessages, BaseURL: c.url, Extra: []byte(c.extra)}))
		_, o, err := b.resolve(Options{Connection: "shed", Model: "bun", Effort: "max"})
		want := log.Options{Connection: "shed", API: "messages", URL: o.URL, Model: "bun", Effort: "max", Adaptive: c.want, Unsure: c.want}
		if err != nil || !reflect.DeepEqual(o, want) {
			t.Errorf("%s: got %+v, %v", name, o, err)
		}
	}
	// What the list does say is what counts.
	_, o, err := b.resolve(Options{Connection: "work", Model: "baker-1"})
	if err != nil || !o.Adaptive || o.Unsure || !slices.Equal(o.Efforts, []string{"low", "high"}) {
		t.Errorf("got %+v, %v", o, err)
	}
	models, err := b.Models("work")
	if err != nil || !models[1].Listed || !*models[1].Adaptive {
		t.Errorf("got %+v, %v", models, err)
	}
}
