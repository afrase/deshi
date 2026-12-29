package engine

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
)

var took = regexp.MustCompile(`\d+\.\d s`)

func TestATurn(t *testing.T) {
	b := newBakery(
		t, nil,
		fake.Reply{
			fake.Thinking("Look first."), fake.Text("I'll look."),
			fake.Command{Command: `cat recipe.txt; echo "$DESHI_CALL" "$(basename "$PWD")"`}, fake.Command{Command: "exit 3"},
		},
		fake.Reply{fake.Arguments(`{"command": "cat > a`), fake.Arguments(`{"wait": 3}`)},
		fake.Reply{fake.Text("It is rye.")},
		fake.Reply{fake.Text("You're welcome.")},
	)
	b.folder = filepath.Join(b.folder, "shop")
	b.must(os.Mkdir(b.folder, 0o700))
	b.must(os.WriteFile(filepath.Join(b.folder, "recipe.txt"), []byte("rye\n"), 0o600))
	b.must(os.WriteFile(filepath.Join(b.folder, "AGENTS.md"), []byte("Use rye."), 0o600))
	c := b.create()
	b.must(c.Send(t.Context(), Prompt{
		ID: "p1", Text: "Which flour?",
		Notes:  []Note{{Kind: "weather", Attrs: [][2]string{{"at", "noon"}}, Text: "Rain"}},
		Images: []Image{{Type: "image/png", Data: []byte("a picture")}},
	}))
	c.ends(1)
	c.say("Thanks")
	c.ends(2)
	if n := len(c.Running()); n != 0 {
		t.Errorf("%d commands run", n)
	}

	got := took.ReplaceAllString(script(c.closeAndCompare()), "T s")
	want := `started
options
turn
input <note kind="weather" at="noon">Rain</note>|Which flour?
request
reply tool_use I'll look.
command
result c1 ended rye
c1 shop
[exit 0, T s]
command
result c2 ended [no output, exit 3, T s]
request
reply tool_use
result c3 not run [not run: the arguments were not valid JSON: {"command": "cat > a]
result c4 not run [not run: the arguments have no command: {"wait": 3}]
request
reply end It is rye.
end done
turn
input Thanks
request
reply end You're welcome.
end done`
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}

	b.checkPrefixes()
	first := string(b.posts()[0].Body)
	for _, want := range []string{
		`"effort":"high"`, `"max_tokens":8000`, `"type":"adaptive"`, "Use rye.", "Which flour?", `"media_type":"image/png"`,
		`"system":"You are a coding agent working with a user in ` + b.folder + `, on `, `not typed by the user."`,
	} {
		if !strings.Contains(first, want) {
			t.Errorf("the first request has no %s:\n%s", want, first)
		}
	}
	// What was streamed is what the reply has in the end.
	var streamed strings.Builder
	for _, e := range c.events() {
		if text, ok := e.Body.(Text); ok && text.Request == 5 {
			streamed.WriteString(text.Text)
		}
	}
	if streamed.String() != "I'll look." {
		t.Errorf("streamed %q", &streamed)
	}
}

func TestAChatGoesOnAfterItWasClosed(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Thinking("Hm"), fake.Text("Yes")}, fake.Reply{fake.Text("Again")}, fake.Reply{fake.Text("Planted")})
	c := b.create()
	c.say("Bake  the\nbread")
	c.ends(1)
	c.closeAndCompare()
	s, err := b.Open(t.Context(), c.Info().ID)
	b.must(err)
	if _, err := b.Open(t.Context(), c.Info().ID); err == nil {
		t.Error("the chat could be opened twice")
	}
	c = b.watch(s)
	c.say("Once more")
	c.ends(2)
	b.checkPrefixes()

	b.must(c.SetOptions(t.Context(), Options{Connection: "work", Model: "gardener-1"}))
	if o := c.Options(); o.Model != "gardener-1" {
		t.Errorf("picked is %+v", o)
	}
	c.say("Now plant")
	c.ends(3)
	last := string(b.posts()[2].Body)
	if !strings.Contains(last, `"model":"gardener-1"`) || strings.Contains(last, `"type":"thinking"`) {
		t.Errorf("another model got %s", last)
	}

	chats, err := b.List(t.Context(), b.folder)
	if err != nil || len(chats) != 1 || chats[0].Title != "Bake the bread" || chats[0].ID != c.Info().ID {
		t.Errorf("the list is %+v, %v", chats, err)
	}
	b.must(b.Delete(t.Context(), chats[0].ID))
	if chats, err := b.List(t.Context(), ""); err != nil || len(chats) != 0 {
		t.Errorf("after a delete the list is %+v, %v", chats, err)
	}
	if err := c.Send(t.Context(), Prompt{Text: "Hello?"}); !errors.Is(err, ErrClosed) {
		t.Errorf("a closed chat says %v", err)
	}
}

// What the host adds stands behind the harness's own lines, and a fork keeps
// what its first chat began with.
func TestTheHostAddsToTheSystemPrompt(t *testing.T) {
	add := "This chat runs in a bakery.\nFrom the user: use rye."
	yes := fake.Reply{fake.Thinking("Hm"), fake.Text("Yes.")}
	b := newBakery(t, func(c *Config) { c.System = func() string { return add } }, yes, yes, yes)
	c := b.create()
	c.asks("Bake")
	add = ""
	c.fork(0, "").asks("Bake again")
	b.create().asks("Bake")
	posts := b.posts()
	for i, want := range []string{`by the user.\n\nThis chat runs in a bakery.\nFrom the user: use rye."`, `use rye."`, `by the user."`} {
		if !strings.Contains(string(posts[i].Body), want) {
			t.Errorf("request %d has no %s:\n%s", i+1, want, posts[i].Body)
		}
	}
}

// The model's earlier thinking is tied to the text it was told first, so a chat
// of an older version keeps its own.
func TestAnOldChatKeepsItsSystemPrompt(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Text("Yes.")})
	l, _, err := log.Create(b.sessions(), log.Session{Folder: b.folder, System: "You bake.", Tools: tools()})
	b.must(err)
	b.must(l.Close())
	s, err := b.Open(t.Context(), filepath.Base(l.Dir()))
	b.must(err)
	c := b.watch(s)
	b.must(c.SetOptions(t.Context(), Options{Connection: "work", Model: "baker-1"}))
	for _, chat := range []*chat{c, c.fork(0, "")} {
		if chat == c {
			chat.asks("Bake")
		} else {
			b.server.Add(fake.Reply{fake.Text("Yes.")})
			chat.asks("Slice")
		}
		if last := string(b.last().Body); !strings.Contains(last, `"system":"You bake."`) {
			t.Errorf("the model got %s", last)
		}
	}
}

func TestATurnEndsWithTheReplyThatEndsIt(t *testing.T) {
	for name, c := range map[string]struct {
		step fake.Step
		how  string
		kind ErrorKind
	}{
		"length":   {fake.Reply{fake.Text("One"), fake.Length}, "length", ""},
		"window":   {fake.Reply{fake.Text("One"), fake.Window}, "failed", KindTooBig},
		"refusal":  {fake.Reply{fake.Text("No"), fake.Command{Command: "touch ran"}, fake.Refusal}, "refused", ""},
		"an error": {fake.HTTPError{Status: 402, Body: "pay"}, "failed", KindNoMoney},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, c.step, fake.Reply{fake.Text("Here I am.")})
			chat := b.create()
			chat.say("Bake")
			end := chat.ends(1)
			if end.How != c.how || c.kind != "" && (end.Error == nil || end.Error.Kind != c.kind) {
				t.Errorf("it ended as %+v, %v", end, end.Error)
			}
			if _, err := os.Stat(filepath.Join(b.folder, "ran")); err == nil {
				t.Error("a command ran")
			}
			chat.say("Are you there?")
			if end := chat.ends(2); end.How != "done" {
				t.Errorf("the next turn ended as %+v, %v", end, end.Error)
			}
			chat.closeAndCompare()
		})
	}
}

// A model that says nothing is asked once more, and told so.
func TestAnEmptyReply(t *testing.T) {
	bake := fake.Reply{fake.Command{Command: "echo rye"}}
	for name, c := range map[string]struct {
		steps []fake.Step
		want  string
	}{
		"once":           {[]fake.Step{bake, fake.Reply{}, fake.Reply{fake.Text("Baked.")}}, "reply end\ninput <note kind=\"continue\">Go on from where you stopped.</note>|\nrequest\nreply end Baked.\nend done"},
		"twice":          {[]fake.Step{bake, fake.Reply{fake.Thinking("Hm")}, fake.Reply{}}, "stopped.</note>|\nrequest\nreply end\n" + "end done"},
		"now and again":  {[]fake.Step{fake.Reply{}, bake, fake.Reply{}, fake.Reply{fake.Text("Baked.")}}, "reply end Baked.\nend done"},
		"without a call": {[]fake.Step{fake.Reply{}, fake.Reply{}}, "input Bake\nrequest\nreply end\ninput <note kind=\"continue\">Go on from where you stopped.</note>|\nrequest\nreply end\n" + "end done"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, c.steps...)
			chat := b.create()
			chat.say("Bake")
			chat.ends(1)
			if got := script(chat.closeAndCompare()); !strings.HasSuffix(got, c.want) {
				t.Errorf("got\n%s", got)
			}
			if n := len(b.posts()); n != len(c.steps) {
				t.Errorf("%d requests were sent", n)
			}
			b.checkPrefixes()
		})
	}
}

// A reply that is cut inside a call goes on, but not forever.
func TestACommandIsTooLong(t *testing.T) {
	cut := fake.Reply{fake.Text("One"), fake.Command{Command: "touch ran"}, fake.Arguments(`{"command": "cat > a`), fake.Length}
	half := fake.HTTPError{Status: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: `data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t1","name":"bash","input":{}}}

data: {"type":"message_delta","delta":{"stop_reason":"max_tokens"}}

`}
	b := newBakery(t, nil, cut, half, fake.Reply{fake.Command{Command: "echo short"}}, cut, cut, cut, fake.Reply{fake.Text("Here.")})
	c := b.create()
	c.say("Bake")
	if end := c.ends(1); end.How != "length" {
		t.Errorf("it ended as %+v, %v", end, end.Error)
	}
	c.say("Are you there?")
	c.ends(2)
	got := told(c.closeAndCompare())
	for _, want := range []string{
		"reply length One\nresult c1 not run [not run: the reply was cut at its length limit]\nresult c2 not run [not run: the reply was cut at its length limit]\n" +
			"request\nreply length\ninput <note kind=\"cut\">Your reply was cut at its length limit, inside a tool call. That call was not run.</note>|\n" +
			"request\nreply tool_use\ncommand\nresult c3 ended short",
		"result c9 not run [not run: the reply was cut at its length limit]\nend length\nturn",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
	if _, err := os.Stat(filepath.Join(b.folder, "ran")); err == nil {
		t.Error("a command ran")
	}
	b.checkPrefixes()
}

func TestContinue(t *testing.T) {
	b := newBakery(
		t, nil,
		fake.HTTPError{Status: 401, Body: "who?"}, fake.HTTPError{Status: 401, Body: "who?"}, // the key goes in one header and then in the other
		fake.Reply{fake.Command{Command: "echo rye"}}, fake.HTTPError{Status: 402, Body: "pay"},
		fake.Reply{fake.Text("One"), fake.Length}, fake.Reply{fake.Text("Two.")},
		fake.Reply{fake.Text("No."), fake.Refusal}, fake.Reply{fake.Text("Well, yes.")},
	)
	c := b.create()
	if err := c.Continue(t.Context()); err == nil || c.turn != nil {
		t.Errorf("an empty chat went on: %v", err)
	}
	c.say("Bake")
	c.ends(1)
	for turn := 2; turn <= 4; turn++ { // after no reply, after a result and after half a reply
		b.must(c.Continue(t.Context()))
		c.ends(turn)
	}
	c.say("Eat")
	c.ends(5)
	b.must(c.Continue(t.Context()))
	c.ends(6)
	want := `turn
input Bake
request
void key refused
end failed key refused (401): who?
turn
request
reply tool_use
command
result c1 ended rye
[exit 0, T s]
request
void no money
end failed no money (402): pay
turn
request
reply length One
end length
turn
input <note kind="continue">Go on from where you stopped.</note>|
request
reply end Two.
end done
turn
input Eat
request
reply refusal No.
end refused
turn
request
reply end Well, yes.
end done`
	if got := told(c.closeAndCompare()); !strings.HasSuffix(got, want) {
		t.Errorf("got\n%s", got)
	}
	b.checkPrefixes()
	for _, turns := range [][2]int{{0, 2}, {3, 4}, {6, 7}} { // the same request, not one more message
		posts := b.posts()
		if first, again := string(posts[turns[0]].Body), string(posts[turns[1]].Body); first != again {
			t.Errorf("Continue sent\n%s\nafter\n%s", again, first)
		}
	}
}

func TestSendRefuses(t *testing.T) {
	silence := make(chan struct{})
	b := newBakery(t, nil, fake.Reply{fake.Text("Yes"), fake.Silence(silence)})
	s, err := b.Create(t.Context(), b.folder, Options{})
	b.must(err)
	c := b.watch(s)
	if err := c.Send(t.Context(), Prompt{Text: "Bake"}); err == nil || err.Error() != "no model is picked" {
		t.Errorf("without a model: %v", err)
	}
	if err := c.SetOptions(t.Context(), Options{Connection: "home", Model: "x"}); err == nil {
		t.Error("a connection that isn't there was picked")
	}
	b.must(c.SetOptions(t.Context(), Options{Connection: "work", Model: "baker-1"}))
	for name, p := range map[string]Prompt{
		"nothing":      {Text: " \n"},
		"a wrong type": {Images: []Image{{Type: "image/tiff", Data: []byte("x")}}},
		"no picture":   {Images: []Image{{Type: "image/png"}}},
	} {
		if err := c.Send(t.Context(), p); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	c.say("Bake")
	if err := c.Send(t.Context(), Prompt{Text: "Bake"}); !errors.Is(err, ErrRunning) {
		t.Errorf("in a turn: %v", err)
	}
	if err := c.SetOptions(t.Context(), Options{Connection: "work", Model: "gardener-1"}); !errors.Is(err, ErrRunning) {
		t.Errorf("options in a turn: %v", err)
	}
	close(silence)
	c.ends(1)
	if got := script(c.closeAndCompare()); strings.Count(got, "input") != 1 {
		t.Errorf("the chat has\n%s", got)
	}
}

// What is picked already is not written again, also if the model takes no
// effort.
func TestTheSameModelIsPickedAgain(t *testing.T) {
	b := newBakery(t, nil)
	c := b.create()
	for range 2 {
		b.must(c.SetOptions(t.Context(), Options{Connection: "work", Model: "gardener-1"}))
	}
	if got := script(c.closeAndCompare()); strings.Count(got, "\noptions") != 2 {
		t.Errorf("got\n%s", got)
	}
}
