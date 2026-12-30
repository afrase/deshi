package engine

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
)

// Not every server takes back what its own model has thought. If it says so, it is
// never sent to it again; if not, it is left out of the chat.
func TestAServerDoesNotTakeItsThinkingBack(t *testing.T) {
	const named = `{"error":{"message":"'messages.2' : property 'reasoning_content' is unsupported"}}`
	thinks := fake.Reply{fake.Thinking("Hm"), fake.Command{Command: "echo rye"}}
	yes := fake.Reply{fake.Thinking("So"), fake.Text("Yes.")}
	for name, c := range map[string]struct {
		no      string
		want    string // T is a request with thinking in it
		shrunk  int
		another string
	}{
		"named":  {named, "0 0T 0 0", 0, "0 0"},
		"a word": {`{"error":{"message":"Bad request"}}`, "0 0T 0 0T", 1, "0 0T"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, thinks, fake.HTTPError{Status: 400, Body: c.no}, yes, yes, thinks, yes)
			b.over(APIChat)
			b.silent(fake.Model{Efforts: []string{"high"}})
			chat := b.createSilent("high")
			chat.asks("Bake")
			chat.asks("Again")
			if got := looks(b.posts()); got != c.want || b.efforts() != "high|high|high|high" {
				t.Errorf("the requests had %s and the efforts %s", got, b.efforts())
			}
			if n := count[Shrunk](chat.closeAndCompare(), nil); n != c.shrunk {
				t.Errorf("something was left out of the chat %d times", n)
			}
			b.createSilent("high").asks("Bake")
			if got := looks(b.posts()[4:]); got != c.another {
				t.Errorf("in another chat the requests had %s", got)
			}
		})
	}
}

// A model that takes tools and an effort together only over another API says which.
// If that one isn't to be had, the chat goes on without the effort.
func TestAnEffortBesideTools(t *testing.T) {
	no := fake.HTTPError{Status: 400, Body: `{"error":{"param":"reasoning_effort","message":"Function tools with reasoning_effort are not supported for loaf in /v1/chat/completions. Please use /v1/responses instead."}}`}
	yes := fake.Reply{fake.Text("Yes.")}
	for name, c := range map[string]struct {
		over  API
		steps []fake.Step
		want  string
	}{
		"the user wants this API": {APIChat, []fake.Step{no, yes, yes}, "CCC high|-|-"},
		"the server has no other": {"", []fake.Step{no, yes, yes}, "RMCCC high|high|high|-|-"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, c.steps...)
			b.elsewhere(APIChat, nil)
			b.over(c.over)
			chat := b.createSilent("high")
			chat.asks("Bake")
			chat.asks("Again")
			if got := b.asked() + " " + b.efforts(); got != c.want {
				t.Errorf("the requests were %s", got)
			}
			if got := refusedEfforts(chat.closeAndCompare()); got != "high" {
				t.Errorf("the chat says that these were refused: %q", got)
			}
		})
	}
}

// The same if the chat is there already, and the others are asked first. A chat that
// knows that they are no use asks none of them, nor does a question.
func TestAnEffortBesideToolsLater(t *testing.T) {
	no := fake.HTTPError{Status: 400, Body: `{"error":{"message":"Function tools with reasoning_effort are not supported for loaf in /v1/chat/completions. Please use /v1/responses instead."}}`}
	yes := fake.Reply{fake.Text("Yes.")}
	high := Options{Connection: "work", Model: "loaf", Effort: "high"}
	for name, c := range map[string]struct {
		listed []string // nil: a turn has shown it
		want   string
	}{
		"the list named it":   {[]string{pathOf[APIChat]}, "C CRMC C CRMC high|high|high|-"},
		"a turn has shown it": {nil, "RMC CC C CC high|-"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, yes, no, yes, yes, no, yes)
			b.elsewhere(APIChat, nil)
			if c.listed != nil {
				b.server.SetModels(fake.Model{ID: "loaf", APIs: c.listed, Efforts: []string{"high"}})
				_, err := b.Refresh(t.Context(), "work")
				b.must(err)
				b.edit(func(c *Connection) { c.Models = map[string]Said{"loaf": {Efforts: []string{"high"}}} })
			}
			chat := b.createSilent("")
			var asked []string
			since := func() {
				all := strings.Join(asked, "")
				asked = append(asked, strings.TrimPrefix(b.asked(), all))
			}
			chat.asks("Bake")
			since()
			b.must(chat.SetOptions(t.Context(), high))
			chat.asks("Again")
			since()
			efforts := strings.Split(b.efforts(), "|")[len(asked[0]):]
			chat.asks("Again")
			since()
			if m := b.loaf(); m.API != APIChat {
				t.Errorf("then it is %+v", m)
			}
			if got := refusedEfforts(chat.closeAndCompare()); got != "high" {
				t.Errorf("the chat says that these were refused: %q", got)
			}
			if c.listed != nil { // as if nobody had learned anything
				_, err := b.Refresh(t.Context(), "work")
				b.must(err)
			}
			_, err := b.createSilent("high").Ask(t.Context(), question)
			b.must(err)
			since()
			if got := strings.Join(asked, " ") + " " + strings.Join(efforts, "|"); got != c.want {
				t.Errorf("the requests were %s, want %s", got, c.want)
			}
		})
	}
}

// What a server doesn't know of our own fields is left out from then on, however it
// says so, and the reply still comes.
func TestAServerLacksFieldsOfChatCompletions(t *testing.T) {
	yes := fake.Reply{fake.Text("Yes.")}
	lacks := []string{"stream_options", "store", "prompt_cache_key", "cache_control"}
	for name, c := range map[string]struct {
		refuses fake.Step
		most    int // requests for the first message
	}{
		"one at a time": {nil, 5},
		"all at once":   {fake.HTTPError{Status: 422, Body: `{"detail":[{"loc":["body","stream_options"]},{"loc":["body","store"]},{"loc":["body","prompt_cache_key"]},{"loc":["body","cache_control"]}]}`}, 2},
		"in odd words":  {fake.HTTPError{Status: 400, Body: "what?"}, 5},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, yes, yes, yes)
			b.edit(func(c *Connection) { c.API, c.Cache = APIChat, CacheMinutes })
			b.silent(fake.Model{Efforts: []string{"high"}, Lacks: lacks, Refuses: c.refuses})
			chat := b.createSilent("high")
			chat.asks("Bake")
			n := len(b.posts())
			chat.asks("Again")
			b.createSilent("high").asks("Bake")
			if len(b.posts()) != n+2 || n > c.most {
				t.Errorf("%d requests were sent for the first message, and then %d", n, len(b.posts())-n)
			}
			last := string(b.last().Body)
			if slices.ContainsFunc(lacks, func(field string) bool { return strings.Contains(last, `"`+field+`"`) }) || !strings.Contains(last, `"reasoning_effort":"high"`) {
				t.Errorf("the last one is %s", last)
			}
		})
	}
}

// The user's longest reply has two names over this API, and a server may know only
// the older one. A server that refuses the number itself is told no other.
func TestTheOlderNameOfTheLongestReply(t *testing.T) {
	yes := fake.Reply{fake.Text("Yes.")}
	b := newBakery(t, nil, yes, yes, yes)
	b.over(APIChat)
	b.silent(fake.Model{Lacks: []string{"max_completion_tokens"}})
	b.edit(func(c *Connection) { c.Limits = map[string]Limits{"loaf": {Output: 4000}} })
	c := b.createSilent("")
	c.asks("Bake")
	c.asks("Again")
	b.createSilent("").asks("Bake")
	posts := b.posts()
	if len(posts) != 4 || !strings.Contains(string(posts[0].Body), `"max_completion_tokens":4000`) {
		t.Errorf("%d requests were sent, the first is %s", len(posts), posts[0].Body)
	}
	for _, r := range posts[1:] {
		if body := string(r.Body); !strings.Contains(body, `"max_tokens":4000`) || strings.Contains(body, "max_completion_tokens") {
			t.Errorf("then it was sent %s", body)
		}
	}
	c.closeAndCompare()

	tooLong := fake.HTTPError{Status: 400, Body: `{"error":{"param":"max_completion_tokens","message":"max_completion_tokens is too large: 4000. This model supports at most 2000."}}`}
	b = newBakery(t, nil, slices.Repeat([]fake.Step{tooLong}, 6)...)
	b.over(APIChat)
	b.silent(fake.Model{})
	b.edit(func(c *Connection) { c.Limits = map[string]Limits{"loaf": {Output: 4000}} })
	c = b.createSilent("")
	c.say("Bake")
	if end := c.ends(1); end.Error == nil || !strings.Contains(end.Error.Message, "at most 2000") {
		t.Errorf("it ended as %+v, %v", end, end.Error)
	}
	for _, r := range b.posts() {
		if strings.Contains(string(r.Body), `"max_tokens"`) {
			t.Errorf("it was sent %s", r.Body)
		}
	}
}

// The server's list may name the one API that a model has. Then no other is tried.
func TestTheListNamesChatCompletions(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Text("Yes.")})
	b.over("")
	b.server.SetModels(fake.Model{ID: "loaf", APIs: []string{pathOf[APIChat]}})
	if _, err := b.Refresh(t.Context(), "work"); err != nil {
		t.Fatal(err)
	}
	if m := b.loaf(); m.API != APIChat || m.APIFrom != FromServer {
		t.Errorf("it is said to be %+v", m)
	}
	b.createSilent("").asks("Bake")
	if got := b.asked(); got != "C" {
		t.Errorf("it was asked over %s", got)
	}
}

// The user may say in which field a server wants its model's thinking back.
func TestTheFieldForReasoning(t *testing.T) {
	yes := fake.Reply{fake.Thinking("Hm"), fake.Text("Yes.")}
	for field, want := range map[string]string{"": "0 0T", "none": "0 0"} {
		b := newBakery(t, nil, yes, yes)
		b.over(APIChat)
		b.silent(fake.Model{})
		b.edit(func(c *Connection) { c.Reasoning = field })
		chat := b.createSilent("")
		chat.asks("Bake")
		chat.asks("Again")
		if got := looks(b.posts()); got != want {
			t.Errorf("with %q the requests had %s", field, got)
		}
	}
}

func TestReasoningBesideAnAnswerAndACall(t *testing.T) {
	for _, field := range []string{"", "none", "reasoning_content"} {
		t.Run(field, func(t *testing.T) {
			reply := fake.Reply{fake.Thinking("Checking."), fake.Text("Done."), fake.Command{Command: "echo rye"}}
			b := newBakery(t, nil, reply, yes, yes)
			b.over(APIChat)
			b.edit(func(c *Connection) { c.Reasoning = field })
			chat := b.create()
			chat.asks("First")
			chat.asks("Second")
			// The first follow-up carries the result. The next turn keeps the same reply.
			posts := b.posts()
			if len(posts) != 3 {
				t.Fatalf("got %d requests, want 3", len(posts))
			}
			for _, post := range posts[1:] {
				var request struct{ Messages []map[string]json.RawMessage }
				b.must(json.Unmarshal(post.Body, &request))
				m := request.Messages[2]
				if string(m["role"]) != `"assistant"` || string(m["content"]) != `"Done."` {
					t.Fatalf("the earlier reply is %s", m)
				}
				var calls []struct {
					ID       string
					Function struct{ Name, Arguments string }
				}
				b.must(json.Unmarshal(m["tool_calls"], &calls))
				if len(calls) != 1 || calls[0].ID != "call_01" || calls[0].Function.Name != "bash" || !strings.Contains(calls[0].Function.Arguments, "echo rye") {
					t.Errorf("got calls %s", m["tool_calls"])
				}
				want := `"Checking."`
				if field == "none" {
					want = ""
				}
				if string(m["reasoning_content"]) != want || (m["reasoning_details"] != nil) != (field == "") {
					t.Errorf("with %q the reply is %s", field, m)
				}
			}
		})
	}
}
