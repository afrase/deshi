package deshi

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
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
		"You are a coding agent. Folder: " + b.folder,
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

func TestATurnEndsWithTheReplyThatEndsIt(t *testing.T) {
	for name, c := range map[string]struct {
		step fake.Step
		how  string
		kind ErrorKind
	}{
		"length":        {fake.Reply{fake.Text("One"), fake.Command{Command: "touch ran"}, fake.Length}, "length", ""},
		"window":        {fake.Reply{fake.Text("One"), fake.Command{Command: "touch ran"}, fake.Window}, "failed", KindTooBig},
		"refusal":       {fake.Reply{fake.Text("No"), fake.Command{Command: "touch ran"}, fake.Refusal}, "refused", ""},
		"nothing":       {fake.Reply{}, "done", ""},
		"an error":      {fake.HTTPError{Status: 529, Body: "busy"}, "failed", KindOverloaded},
		"a broken line": {fake.Reply{fake.Text("One"), fake.Break{}}, "failed", KindBroken},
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
