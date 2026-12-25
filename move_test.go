package deshi

import (
	"errors"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/connect"
	"github.com/afrase/deshi/internal/log"
)

// asked says over which API each request for a reply came: R for Responses, M for
// Messages, C for Chat Completions.
func (b *bakery) asked() string {
	var all []string
	for _, r := range b.posts() {
		all = append(all, map[string]string{"messages": "M", "responses": "R", "completions": "C"}[path.Base(r.Path)])
	}
	return strings.Join(all, "")
}

// elsewhere is a server's silent model that takes only one of the APIs, on a
// connection for which the user has chosen none.
func (b *bakery) elsewhere(only API, refuses fake.Step) {
	b.t.Helper()
	b.over("")
	b.silent(fake.Model{Adaptive: true, Efforts: []string{"high"}, APIs: []string{pathOf[only]}, Elsewhere: refuses})
}

// pathOf has the ends of the paths, as the fake server names its APIs.
var pathOf = map[API]string{APIMessages: "messages", APIResponses: "responses", APIChat: "chat/completions"}

// movesOf gives what the events say of moves to another API.
func movesOf(events []Event) (all []OptionsChanged) {
	for _, e := range events {
		if o, ok := e.Body.(OptionsChanged); ok && o.Moved != "" {
			all = append(all, o)
		}
	}
	return all
}

// What a server says that doesn't have an API or a model over it, and what is
// about something else.
func TestWhatRefusesAnAPI(t *testing.T) {
	a := attempt{options: log.Options{API: "responses", Model: "mill/unknown model-image", Effort: "high"}}
	for name, c := range map[string]struct {
		failure log.Error
		want    bool
	}{
		"404":                    {log.Error{Kind: "not found", Status: 404, Message: "https://oven.example/v1/responses: Not Found"}, true},
		"405":                    {log.Error{Kind: "refused", Status: 405, Message: "Method Not Allowed"}, true},
		"400 of the model":       {log.Error{Kind: "refused", Status: 400, Param: "model", Message: "no"}, true},
		"a code":                 {log.Error{Kind: "not found", Status: 400, Code: "model_not_found", Message: "no"}, true},
		"in the words of a list": {log.Error{Kind: "refused", Status: 400, Message: "Unknown model: mill/unknown model-image"}, true},
		"not supported":          {log.Error{Kind: "refused", Status: 400, Message: "The model mill/unknown model-image is not supported"}, true},
		"it does not exist":      {log.Error{Kind: "refused", Status: 400, Message: "The model `mill/unknown model-image` does not exist"}, true},
		"it names another":       {log.Error{Kind: "refused", Status: 400, Message: "Reasoning effort needs /v1/chat/completions here"}, true},
		"it names this one":      {log.Error{Kind: "refused", Status: 400, Message: "This model isn't available in the Responses API"}, true},
		"an error in a 200":      {log.Error{Kind: "not found", Status: 200, Code: "model_not_found", Message: "no"}, true},

		"no server":          {log.Error{Kind: "not found", Message: "is not the address of a server"}, false},
		"another place":      {log.Error{Kind: "not found", Status: 307, Message: "It is at https://mill.example/v1/messages"}, false},
		"the key":            {log.Error{Kind: "key refused", Status: 401, Message: "Unknown model"}, false},
		"not allowed":        {log.Error{Kind: "refused", Status: 403, Message: "The model is not available"}, false},
		"overloaded":         {log.Error{Kind: "overloaded", Status: 503, Message: "The model is not available"}, false},
		"broken":             {log.Error{Kind: "server error", Status: 500, Message: "/v1/messages"}, false},
		"too long":           {log.Error{Kind: "too big", Status: 400, Message: "too long for this model"}, false},
		"a field":            {log.Error{Kind: "refused", Status: 400, Param: "include", Message: "Unknown parameter: 'include'."}, false},
		"the effort":         {log.Error{Kind: "refused", Status: 400, Message: "reasoning.effort is not supported on this model"}, false},
		"the images":         {log.Error{Kind: "refused", Status: 400, Message: "This model does not support image input"}, false},
		"a page to read":     {log.Error{Kind: "refused", Status: 400, Message: "Bad. See https://oven.example/docs/api/messages"}, false},
		"the chat":           {log.Error{Kind: "refused", Status: 400, Message: "messages.1: the user speaks twice"}, false},
		"too long, upstream": {log.Error{Kind: "refused", Status: 400, Message: "Error in chat completions: this model's maximum context length is 8192 tokens, use fewer"}, false},
		"too many tokens":    {log.Error{Kind: "refused", Status: 400, Message: "Invalid chat completion request: too many tokens in the prompt"}, false},
		"upstream lacks it":  {log.Error{Kind: "refused", Status: 400, Message: "tool_stream is not supported in /v1/chat/completions"}, false},
		"a place in it":      {log.Error{Kind: "refused", Status: 400, Param: "input[3].type", Message: "Not supported in the Responses API"}, false},
		"it lists them":      {log.Error{Kind: "refused", Status: 400, Message: "Supported endpoints: /v1/chat/completions"}, true},
		"it asks back":       {log.Error{Kind: "refused", Status: 400, Message: "Did you mean /v1/messages?"}, true},
		"where it asked":     {log.Error{Kind: "refused", Status: 400, Message: "POST /v1/chat/completions: input.3 has no output"}, false},
		"what we don't know": {log.Error{Kind: "refused", Status: 400, Message: "Bad request"}, false},
	} {
		if got := a.refusesAPI(&c.failure); got != c.want {
			t.Errorf("%s: got %v", name, got)
		}
		begun := a
		begun.begun = true
		if begun.refusesAPI(&c.failure) {
			t.Errorf("%s: also after the reply had begun", name)
		}
	}
}

// The same over Chat Completions. A model that needs another API may have it said
// in many words.
func TestWhatRefusesChatCompletions(t *testing.T) {
	a := attempt{options: log.Options{API: "chat", Model: "loaf", Effort: "high"}}
	for message, want := range map[string]bool{
		"This is not a chat model and thus not supported in the v1/chat/completions endpoint. Did you mean to use v1/completions?":  true,
		"Function tools with reasoning_effort are not supported for loaf in /v1/chat/completions. Please use /v1/responses instead": true,
		"loaf is not supported by chat completions":                      true,
		"Unknown parameter: 'stream_options'.":                           false,
		"'messages.2' : property 'reasoning_content' is unsupported":     false,
		"reasoning_effort: this model does not support it":               false,
		"The model loaf does not support image input":                    false,
		"The last message of a chat completion must be from the user.":   false,
		"This model's maximum context length is 8000 tokens, you see it": false,
		"body/messages/0/content must be string":                         false,
		"/messages/3/tool_call_id: no call has this id":                  false,
		"/messages must only have known roles":                           false,
		"Use the Messages API.":                                          true,
		"Only served at /v1/messages.":                                   true,
		"This is only for /v1/responses, not for /v1/chat/completions":   true,
	} {
		if got := a.refusesAPI(&log.Error{Kind: "refused", Status: 400, Message: message}); got != want {
			t.Errorf("%q: got %v", message, got)
		}
	}
}

// Nothing is sent to find out over which API a model is served but the user's
// own message. It goes out once more over the next, and that is remembered.
func TestAModelOverAnotherAPI(t *testing.T) {
	odd := fake.HTTPError{Status: 400, Body: `{"error":{"message":"This model is only served over /v1/messages"}}`}
	for name, c := range map[string]struct {
		only    API
		refuses fake.Step
		want    string
		said    string
	}{
		"the first one":    {"responses", nil, "RR", ""},
		"a 404":            {"messages", nil, "RMM", "does not exist"},
		"no such address":  {"messages", fake.HTTPError{Status: 404, Body: "404 page not found"}, "RMM", "404 page not found"},
		"in its own words": {"messages", odd, "RMM", "only served over"},
		"the last one":     {"chat", nil, "RMCC", "does not exist"},
		"it names two":     {"chat", fake.HTTPError{Status: 400, Body: `{"error":{"message":"Use /v1/chat/completions, not /v1/messages"}}`}, "RMCC", "Use /v1"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, fake.Reply{fake.Thinking("Hm"), fake.Command{Command: "echo rye"}}, fake.Reply{fake.Text("Rye.")}, fake.Reply{fake.Text("Yes.")}, fake.Reply{fake.Text("Yes.")})
			b.elsewhere(c.only, c.refuses)
			if m := b.loaf(); m.API != APIResponses || m.APIFrom != FromNobody {
				t.Errorf("before all it is %+v", m)
			}
			chat := b.createSilent("high")
			chat.say("Bake")
			if end := chat.ends(1); end.How != "done" {
				t.Fatalf("it ended as %+v, %v", end, end.Error)
			}
			if got := b.asked(); got != c.want {
				t.Errorf("it was asked over %s", got)
			}
			// The chat and any other one know it from now on.
			chat.asks("Again")
			b.createSilent("high").asks("Bake")
			if got := b.asked(); got != c.want+strings.Repeat(c.want[len(c.want)-1:], 2) {
				t.Errorf("then it was asked over %s", got)
			}
			if m := b.loaf(); m.API != c.only || c.said != "" && m.APIFrom != FromRefusal {
				t.Errorf("then it is %+v", m)
			}
			moves := movesOf(chat.closeAndCompare())
			switch {
			case c.said == "":
				if len(moves) != 0 {
					t.Errorf("it moved: %+v", moves)
				}
			case len(moves) != 1 || moves[0].API != c.only || !strings.HasPrefix(moves[0].Moved, "responses: ") || !strings.Contains(moves[0].Moved, c.said):
				t.Errorf("the chat says of it %+v", moves)
			}
		})
	}
}

// If the server's list says over which API it is, nothing is refused at all.
func TestAListNamesTheAPI(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Text("Yes.")})
	b.over("")
	b.server.SetModels(fake.Model{ID: "baker-1", APIs: []string{"messages"}, Efforts: []string{"high"}})
	_, err := b.Refresh(t.Context(), "work")
	b.must(err)
	b.create().asks("Bake")
	if got := b.asked(); got != "M" {
		t.Errorf("it was asked over %s", got)
	}
}

// If no API is left the first refusal says the most, and nothing is learned.
func TestNoAPITakesTheModel(t *testing.T) {
	no := func(words string) fake.Step { return fake.HTTPError{Status: 404, Body: words} }
	b := newBakery(t, nil, slices.Repeat([]fake.Step{no("rye is out"), no("nothing here"), no("nothing here")}, 2)...)
	b.over("")
	b.silent(all)
	c := b.createSilent("max")
	want := func(err *Error) {
		t.Helper()
		if err == nil || err.Kind != KindNotFound || !strings.Contains(err.Message, "rye is out") || strings.Contains(err.Message, "nothing here") ||
			!strings.Contains(err.Message, "asked over responses, messages, chat, and the API can be chosen") {
			t.Errorf("it ended with %v", err)
		}
	}
	c.say("Bake")
	want(c.ends(1).Error)
	_, err := c.Ask(t.Context(), question)
	failed, _ := errors.AsType[*Error](err)
	want(failed)
	if got := b.asked(); got != "RMCRMC" {
		t.Errorf("it was asked over %s", got)
	}
	if m := b.loaf(); m.API != APIResponses || m.APIFrom != FromNobody {
		t.Errorf("then it is %+v", m)
	}
	if o := c.Options(); o.Effort != "max" {
		t.Errorf("picked is %+v", o)
	}
	if moves := movesOf(c.closeAndCompare()); moves != nil {
		t.Errorf("it moved: %+v", moves)
	}
}

// Each API is tried once in a turn, also if the server's words are those of a
// refused request, which else would be sent again with less in it.
func TestEachAPIIsTriedOnce(t *testing.T) {
	no := fake.HTTPError{Status: 400, Body: `{"error":{"message":"Unknown model: loaf"}}`}
	b := newBakery(t, nil, slices.Repeat([]fake.Step{no}, 20)...)
	b.over("")
	b.silent(all)
	c := b.createSilent("max")
	b.must(c.Send(t.Context(), Prompt{Text: "Bake", Images: []Image{{Type: "image/png", Data: []byte("a loaf")}}}))
	want := "Unknown model: loaf (it was asked over responses, messages, chat, and the API can be chosen for the model or the connection)"
	if end := c.ends(1); end.Error == nil || end.Error.Message != want {
		t.Errorf("it ended as %+v, %v", end, end.Error)
	}
	if _, err := c.Ask(t.Context(), question); err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Errorf("the question ended with %v", err)
	}
	if got := b.asked(); got != "RMCRMC" {
		t.Errorf("it was asked over %s", got)
	}
	c.closeAndCompare()
}

// What the user has chosen stays, also if the server doesn't take it.
func TestTheUsersAPIStays(t *testing.T) {
	for name, choose := range map[string]func(*Connection){
		"for the connection": func(c *Connection) { c.API = APIResponses },
		"for the model":      func(c *Connection) { c.API, c.Models = APIMessages, map[string]Said{"loaf": {API: APIResponses}} },
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil)
			b.elsewhere("messages", nil)
			b.edit(choose)
			c := b.createSilent("")
			c.say("Bake")
			if end := c.ends(1); end.Error == nil || !strings.Contains(end.Error.Message, "the API responses is chosen for it") {
				t.Errorf("it ended as %+v, %v", end, end.Error)
			}
			if got := b.asked(); strings.ContainsAny(got, "MC") {
				t.Errorf("it was asked over %s", got)
			}
		})
	}
}

// Other failures are no reason to move, nor is any that comes when the model has
// begun to answer.
func TestWhatKeepsTheAPI(t *testing.T) {
	status := func(code int, body string) fake.Step { return fake.HTTPError{Status: code, Body: body} }
	for name, steps := range map[string][]fake.Step{
		"the key":     slices.Repeat([]fake.Step{status(401, "no")}, 2), // in both headers
		"money":       {status(402, "pay")},
		"not allowed": {status(403, "This model is not available")},
		"too long":    slices.Repeat([]fake.Step{status(413, "too long")}, 4),
		"overloaded":  slices.Repeat([]fake.Step{overloaded}, 8),
		"it has begun": slices.Repeat([]fake.Step{fake.Reply{
			fake.Text("Half"), fake.StreamError{Type: "model_not_found", Message: "The model does not exist"},
		}}, 3),
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, steps...)
			b.over("")
			b.silent(all)
			c := b.createSilent("")
			c.say("Bake")
			if end := c.ends(1); end.How != "failed" {
				t.Errorf("it ended as %+v", end)
			}
			if got := b.asked(); strings.ContainsAny(got, "MC") {
				t.Errorf("it was asked over %s", got)
			}
		})
	}
}

// A chat whose model isn't served over its API any more goes on over another,
// also with a summary or a question. The reasoning stays behind, all else comes.
func TestAChatMoves(t *testing.T) {
	yes := fake.Reply{fake.Thinking("So"), fake.Text("Yes.")}
	for name, c := range map[string]struct {
		do   func(*chat)
		want string // the APIs after the first turn
		kept bool
	}{
		"in a turn":        {func(c *chat) { c.asks("And now?") }, "RM", true},
		"in a summary":     {func(c *chat) { c.compact("", false); c.ends(2) }, "RM", true},
		"with a question":  {func(c *chat) { _, err := c.Ask(c.b.t.Context(), question); c.b.must(err) }, "RM", false},
		"and a fork of it": {func(c *chat) { c.fork(0, "").asks("And now?") }, "RM", true},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, fake.Reply{fake.Thinking("Hm"), fake.Text("Look"), fake.Command{Command: "echo rye"}}, yes, yes)
			b.elsewhere("responses", nil)
			chat := b.createSilent("high")
			chat.asks("Bake")
			b.server.SetModels(fake.Model{ID: "loaf", Silent: true, Adaptive: true, Efforts: []string{"high"}, APIs: []string{"messages"}})
			c.do(chat)
			if got := b.asked(); got != "RR"+c.want {
				t.Fatalf("it was asked over %s", got)
			}
			body := string(b.last().Body)
			if strings.Contains(body, "encrypted_content") || !strings.Contains(body, `"text":"Look"`) || !strings.Contains(body, `echo rye`) {
				t.Errorf("over the other API it got %s", body)
			}
			if m := b.loaf(); (m.API == APIMessages) != c.kept {
				t.Errorf("then it is %+v", m)
			}
			chat.closeAndCompare()
		})
	}
}

// What one chat has found out moves the others too. Each says so, once.
func TestAnotherChatFoundTheMove(t *testing.T) {
	yes := fake.Reply{fake.Thinking("Hm"), fake.Text("Yes.")}
	for name, next := range map[string]func(*chat){
		"in the next turn":    func(c *chat) { c.asks("And now?") },
		"with another effort": func(c *chat) { c.b.must(c.SetOptions(c.b.t.Context(), Options{Connection: "work", Model: "loaf"})) },
		"the user's choice":   func(c *chat) { c.b.over(APIMessages); c.asks("And now?") },
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, yes, yes, yes, yes)
			b.elsewhere("responses", nil)
			first := b.createSilent("high")
			first.asks("Bake")
			b.server.SetModels(fake.Model{ID: "loaf", Silent: true, Adaptive: true, Efforts: []string{"high"}, APIs: []string{"messages"}})
			b.createSilent("high").asks("Bake")
			next(first)
			first.asks("Again")
			if got := b.asked(); !strings.HasPrefix(got, "RRMM") || strings.Contains(got[2:], "R") {
				t.Errorf("it was asked over %s", got)
			}
			moves := movesOf(first.closeAndCompare())
			if name == "the user's choice" {
				if moves != nil {
					t.Errorf("it is told of %+v", moves)
				}
				return
			}
			if len(moves) != 1 || moves[0].API != APIMessages || moves[0].Moved != "responses: the server has refused the model there before" {
				t.Errorf("it is told of %+v", moves)
			}
		})
	}
}

// From each API to each other one. Only what the model thought stays behind.
func TestAChatMovesFromEachToEach(t *testing.T) {
	letter := map[API]string{APIResponses: "R", APIMessages: "M", APIChat: "C"}
	for _, from := range connect.Order {
		for _, to := range connect.Order {
			if from == to {
				continue
			}
			t.Run(string(from+" to "+to), func(t *testing.T) {
				thinks := func(then ...fake.Part) fake.Reply {
					return append(fake.Reply{fake.Thinking("Hm"), fake.Text("Look")}, then...)
				}
				b := newBakery(t, nil, thinks(fake.Command{Command: "echo rye"}), thinks(), thinks(fake.Command{Command: "echo oat"}), thinks(), thinks())
				b.elsewhere(from, nil)
				c := b.createSilent("high")
				c.asks("Bake")
				before := b.asked()
				b.server.SetModels(fake.Model{ID: "loaf", Silent: true, Adaptive: true, Efforts: []string{"high"}, APIs: []string{pathOf[to]}})
				c.asks("And now?")
				got := strings.TrimPrefix(b.asked(), before)
				if !strings.HasPrefix(got, letter[from]) || !strings.HasSuffix(got, strings.Repeat(letter[to], 2)) || len(got) > 4 {
					t.Errorf("after %s it was asked over %s", before, got)
				}
				body := string(b.last().Body)
				if n := len(aThought.FindAllString(body, -1)); n != 1 || !strings.Contains(body, "echo rye") || strings.Count(body, "Look") != 3 {
					t.Errorf("over the other API it got %s", body)
				}
				if got := b.fields(); strings.Contains(got, "-") {
					t.Errorf("the effort got lost: %s", got)
				}
				if m := b.loaf(); m.API != to {
					t.Errorf("then it is %+v", m)
				}
				c.asks("Again")
				if moves := movesOf(c.closeAndCompare()); moves[len(moves)-1].API != to || !strings.HasPrefix(moves[len(moves)-1].Moved, string(from)+": ") {
					t.Errorf("the chat says of it %+v", moves)
				}
			})
		}
	}
}

// What a model has taken over one API proves nothing of the next.
func TestAMoveProvesNothing(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Thinking("Hm"), fake.Command{Command: "echo rye"}}, fake.Reply{fake.Text("Yes.")}, fake.Reply{fake.Text("Yes.")})
	b.elsewhere("responses", nil)
	c := b.createSilent("high")
	c.asks("Bake")
	b.server.SetModels(fake.Model{ID: "loaf", Silent: true, APIs: []string{"messages"}})
	c.say("And now?")
	if end := c.ends(2); end.How != "done" {
		t.Errorf("it ended as %+v, %v", end, end.Error)
	}
	if got := b.asked() + " " + b.fields(); got != "RRRMMM E|E|E|TE|E|-" {
		t.Errorf("the requests were %s", got)
	}
	c.closeAndCompare()
}

// A move is in the log only once the model has answered. Until then Stop and a
// crash leave the chat as it was.
func TestStopAndACrashInAMove(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Thinking("Hm"), fake.Silence(nil)}, fake.Reply{fake.Text("Yes.")}, fake.Reply{fake.Text("Yes.")})
	b.elsewhere("messages", nil)
	c := b.createSilent("high")
	c.say("Bake")
	c.wait("thinking", func(events []Event) bool { return count[Thinking](events, nil) > 0 })
	c.stops()
	if m := b.loaf(); m.API != APIResponses {
		t.Errorf("after Stop it is %+v", m)
	}
	c.asks("Bake")
	if got := b.asked(); got != "RMRM" {
		t.Errorf("it was asked over %s", got)
	}
	records := readLog(t, c.dir)
	at := slices.IndexFunc(records, func(r log.Record) bool { o, ok := r.Body.(log.Options); return ok && o.Moved != "" })
	if at < 0 {
		t.Fatal("the move is not in the log")
	}
	// The crash came before the record of the move, but the list had it already.
	c = c.cutAt(at)
	c.asks("Go on")
	if got := b.asked(); got != "RMRMM" {
		t.Errorf("after the crash it was asked over %s", got)
	}
	c.closeAndCompare()
}

// The header that a server wants for the key may be found on the way to its API. It
// says that the key is wrong only until then.
func TestAServerWithAnotherHeaderAndOneAPI(t *testing.T) {
	for _, only := range connect.Order {
		b := newBakery(t, nil, fake.Reply{fake.Text("Yes.")}, fake.Reply{fake.Text("Yes.")})
		b.elsewhere(only, nil) // the list was open to the key in X-Api-Key
		b.server.SetKeyHeader("Authorization")
		c := b.createSilent("")
		c.asks("Bake")
		n := len(b.posts())
		c.asks("Again")
		if got := len(b.posts()); got != n+1 || path.Base(b.last().Path) != path.Base(pathOf[only]) {
			t.Errorf("%s: then %d requests were sent, the last to %s", only, got-n, b.last().Path)
		}
	}
}

// A server without a list has another root than most: the way to it is found
// first, and the API then.
func TestAServerWithAnotherRootAndOneAPI(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Text("Yes.")}, fake.Reply{fake.Text("Yes.")})
	b.over("")
	b.server.SetModels()
	b.server.SetRoot("")
	b.server.SetAPIs("messages")
	b.edit(func(c *Connection) { c.BaseURL += "/bread" })
	b.must(b.SetKey("work", []byte(secret)))
	c := b.create()
	c.asks("Bake")
	n := len(b.posts())
	c.asks("Again")
	if got := len(b.posts()); got != n+1 || b.last().Path != "/bread/messages" {
		t.Errorf("then %d requests were sent, the last to %s", got-n, b.last().Path)
	}
	if n > 4 {
		t.Errorf("%d requests were sent for the first message", n)
	}
}
