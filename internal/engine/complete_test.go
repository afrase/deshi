package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/keys"
	"github.com/afrase/deshi/prompt"
)

const (
	titled  = "Name the crumbly chat"
	opening = "The flaky crust has to go"
	title   = "Mend the flaky crust"
)

func (b *bakery) complete(model string) (Answer, error) {
	b.t.Helper()
	return b.Complete(b.t.Context(), "work", model, titled, opening)
}

// leavesNothing checks that no words of a completion are on the disk or in the log,
// and that there is no chat.
func (b *bakery) leavesNothing() {
	b.t.Helper()
	b.must(filepath.WalkDir(b.config.Home, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == "sessions" {
				b.t.Errorf("there is a folder for chats: %s", path)
			}
			return nil
		}
		data, err := os.ReadFile(path) //nolint:gosec // nobody else is in the test's folder
		b.noWords(path, string(data))
		return err
	}))
	b.noWords("the log", b.diary.String())
	if chats, err := b.List(b.t.Context(), ""); err != nil || len(chats) > 0 {
		b.t.Errorf("there are the chats %v, %v", chats, err)
	}
}

func (b *bakery) noWords(where, text string) {
	b.t.Helper()
	for _, words := range []string{titled, opening, title, secret} {
		if strings.Contains(text, words) {
			b.t.Errorf("%q is in %s", words, where)
		}
	}
}

// The model gets the two texts and no word more, although there is a prompt, a skill
// and a file of instructions.
func TestComplete(t *testing.T) { both(t, testComplete) }

func testComplete(t *testing.T, over API) {
	stray := func(what string) func() string {
		return func() string { t.Errorf("it asked for %s", what); return "stray" }
	}
	b := newBakery(t, func(c *Config) {
		c.Prompt, c.System = stray("the prompt"), stray("the system text")
		c.Instructions = func(prompt.Data) (string, error) { return stray("the instructions")(), nil }
		c.ProjectInstructions = func(string) bool { stray("the project")(); return true }
	}, fake.Reply{fake.Thinking("Hm"), fake.Text(" " + title + "\n")})
	b.over(over)
	b.must(os.WriteFile(filepath.Join(b.folder, "AGENTS.md"), []byte("stray"), 0o600))
	skill := filepath.Join(b.config.Home, "skills", "proof")
	b.must(os.MkdirAll(skill, 0o700))
	b.must(os.WriteFile(filepath.Join(skill, "SKILL.md"), []byte("---\nname: proof\ndescription: stray\n---\nstray"), 0o600))
	t.Chdir(b.folder)

	answer, err := b.complete("baker-1")
	b.must(err)
	if answer.Text != title || answer.Usage.Output == 0 {
		t.Errorf("got %+v", answer)
	}
	if n := len(b.posts()); n != 1 {
		t.Fatalf("it took %d requests", n)
	}
	var sent map[string]json.RawMessage
	b.must(json.Unmarshal(b.posts()[0].Body, &sent))
	for _, field := range []string{"tools", "tool_choice", "thinking", "cache_control", "prompt_cache_key", "metadata"} {
		if sent[field] != nil {
			t.Errorf("it sent %s: %s", field, sent[field])
		}
	}
	want := map[API][3]string{
		APIMessages: {"messages", `[{"role":"user","content":[{"type":"text","text":"` + opening + `"}]}]`, `"system":"` + titled + `"`},
		APIResponses: {
			"input", `[{"type":"message","role":"developer","content":[{"type":"input_text","text":"` + titled + `"}]},` +
				`{"type":"message","role":"user","content":[{"type":"input_text","text":"` + opening + `"}]}]`, `"store":false`,
		},
		APIChat: {"messages", `[{"role":"system","content":"` + titled + `"},{"role":"user","content":"` + opening + `"}]`, `"store":false`},
	}[over]
	if got := string(sent[want[0]]); got != want[1] || !strings.Contains(string(b.posts()[0].Body), want[2]) {
		t.Errorf("it sent %s", b.posts()[0].Body)
	}
	if got := b.efforts(); got != "low" {
		t.Errorf("the effort was %q", got)
	}
	if got := b.senders("X-Session-Id"); !slices.Equal(got, []string{""}) {
		t.Errorf("it is of the chat %q", got)
	}
	b.leavesNothing()
}

func TestCompleteFails(t *testing.T) {
	yes := fake.Reply{fake.Text(title)}
	refused := fake.HTTPError{Status: 401, Body: "no"}
	for name, c := range map[string]struct {
		steps    []fake.Step
		kind     ErrorKind
		requests int
		usage    bool
	}{
		"the server is busy":  {[]fake.Step{overloaded, fake.Reply{fake.Text("Me"), fake.Break{}}, yes}, "", 3, true},
		"it is always busy":   {slices.Repeat([]fake.Step{overloaded}, 8), KindOverloaded, 8, false},
		"it refuses":          {[]fake.Step{fake.Reply{fake.Text("I can't."), fake.Refusal}}, KindNoAnswer, 1, true},
		"it is cut off":       {[]fake.Step{fake.Reply{fake.Text("Mend the"), fake.Length}}, KindNoAnswer, 1, true},
		"it says nothing":     {[]fake.Step{fake.Reply{}}, KindNoAnswer, 1, true},
		"it is too large":     {[]fake.Step{fake.HTTPError{Status: 413, Body: "too large"}}, KindTooBig, 1, false},
		"the key is refused":  {[]fake.Step{refused, refused}, KindKeyRefused, 2, false},
		"there is no model":   {[]fake.Step{fake.HTTPError{Status: 404, Body: "model: not found"}}, KindNotFound, 1, false},
		"the limit is passed": {[]fake.Step{fake.HTTPError{Status: 402, Body: "pay"}}, KindNoMoney, 1, false},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, c.steps...)
			answer, err := b.complete("baker-1")
			kind := ErrorKind("")
			if e, ok := errors.AsType[*Error](err); ok {
				kind = e.Kind
			}
			if kind != c.kind || (err != nil) != (c.kind != "") || (answer.Text == title) != (err == nil) || err != nil && answer.Text != "" {
				t.Errorf("got %+v, %v", answer, err)
			}
			if (answer.Usage.Output > 0) != c.usage {
				t.Errorf("it took %+v", answer.Usage)
			}
			for _, r := range b.posts() {
				if !strings.Contains(string(r.Body), `"model":"baker-1"`) {
					t.Errorf("another model was asked: %s", r.Body)
				}
			}
			if n := len(b.posts()); n != c.requests {
				t.Errorf("it took %d requests", n)
			}
			b.leavesNothing()
		})
	}
}

func TestCompleteNeedsAllOfIt(t *testing.T) {
	b := newBakery(t, nil)
	for what, c := range map[string][4]string{
		"no connection":      {"", "baker-1", titled, opening},
		"another connection": {"home", "baker-1", titled, opening},
		"no model":           {"work", "", titled, opening},
		"no instructions":    {"work", "baker-1", " \n", opening},
		"no text":            {"work", "baker-1", titled, " \n"},
	} {
		if answer, err := b.Complete(t.Context(), c[0], c[1], c[2], c[3]); err == nil || answer != (Answer{}) {
			t.Errorf("%s: got %+v, %v", what, answer, err)
		}
	}
	if n := len(b.posts()); n != 0 {
		t.Errorf("%d requests were sent", n)
	}
}

// The lowest effort goes out only if somebody says that this model takes it.
func TestCompleteThinksLittle(t *testing.T) { both(t, testCompleteThinksLittle) }

func testCompleteThinksLittle(t *testing.T, over API) {
	yes := fake.Reply{fake.Text(title)}
	b := newBakery(t, nil, yes, yes, yes, yes)
	b.over(over)
	b.silent(all)
	for _, said := range []Said{{}, {Efforts: []string{"high", "odd", "medium"}}, {Efforts: []string{"odd"}}, {NoEffort: true}} {
		b.edit(func(c *Connection) { c.Models = map[string]Said{"loaf": said} })
		_, err := b.complete("loaf")
		b.must(err)
	}
	if got := b.efforts(); got != "-|medium|-|-" {
		t.Errorf("the efforts were %q", got)
	}
	if got := b.sentFields("thinking"); strings.TrimSpace(got) != "" {
		t.Errorf("it was asked to think: %q", got)
	}
}

// A reply is short, and no longer than the model or the user allows.
func TestCompleteIsBounded(t *testing.T) {
	yes := fake.Reply{fake.Text(title)}
	for name, c := range map[string]struct {
		over  API
		model fake.Model
		typed int64
		want  string
	}{
		"unknown":              {APIMessages, fake.Model{}, 0, `"max_tokens":1024,`},
		"a long one":           {APIMessages, fake.Model{Window: 200_000, Output: 64_000}, 0, `"max_tokens":1024,`},
		"a short one":          {APIMessages, fake.Model{Window: 200_000, Output: 500}, 0, `"max_tokens":500,`},
		"a small window":       {APIMessages, fake.Model{Window: 2000}, 0, `"max_tokens":500,`},
		"typed":                {APIMessages, fake.Model{}, 300, `"max_tokens":300,`},
		"for Responses":        {APIResponses, fake.Model{Output: 4000}, 0, `"max_output_tokens":1024,`},
		"for Chat":             {APIChat, fake.Model{}, 0, `"max_completion_tokens":1024,`},
		"typed, for Responses": {APIResponses, fake.Model{}, 64_000, `"max_output_tokens":1024,`},
		"typed, for Chat":      {APIChat, fake.Model{}, 300, `"max_completion_tokens":300,`},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, yes)
			c.model.ID = "bun"
			b.server.SetModels(c.model)
			b.edit(func(conn *Connection) {
				conn.API = c.over
				if c.typed > 0 {
					conn.Limits = map[string]Limits{"bun": {Output: c.typed}}
				}
			})
			_, err := b.Refresh(t.Context(), "work")
			b.must(err)
			_, err = b.complete("bun")
			b.must(err)
			if body := string(b.posts()[0].Body); !strings.Contains(body, c.want) {
				t.Errorf("it sent %s", body)
			}
		})
	}
}

// A server that doesn't take the limit gets the request without it, over the same API.
func TestCompleteWithoutTheLimit(t *testing.T) {
	unknown := func(field string) string {
		return `{"error":{"code":"unknown_parameter","message":"Unknown parameter: '` + field + `'. It is not supported by the Responses API."}}`
	}
	for name, c := range map[string]struct {
		over    API
		refuses []string // the fields
		says    func(field string) string
		want    string // the field that the last request has
	}{
		"by name":             {APIResponses, []string{"max_output_tokens"}, unknown, ""},
		"and no API chosen":   {"", []string{"max_output_tokens"}, unknown, ""},
		"in odd words":        {APIResponses, []string{"max_output_tokens"}, func(string) string { return "what?" }, ""},
		"only the newer name": {APIChat, []string{"max_completion_tokens"}, unknown, "max_tokens"},
		"both names":          {APIChat, []string{"max_completion_tokens", "max_tokens"}, unknown, ""},
	} {
		t.Run(name, func(t *testing.T) {
			refused := 0
			b := newBakery(t, func(conf *Config) {
				conf.HTTP = &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
					if r.Method != http.MethodPost {
						return http.DefaultTransport.RoundTrip(r)
					}
					body, err := io.ReadAll(r.Body)
					if err != nil {
						return nil, err
					}
					for _, field := range c.refuses {
						if strings.Contains(string(body), `"`+field+`":`) {
							refused++
							return &http.Response{StatusCode: http.StatusBadRequest, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(c.says(field))), Request: r}, nil
						}
					}
					r.Body = io.NopCloser(bytes.NewReader(body))
					return http.DefaultTransport.RoundTrip(r)
				})}
			}, fake.Reply{fake.Text(title)})
			b.over(c.over)
			b.silent(all) // else the list says which API it is
			answer, err := b.complete("loaf")
			if err != nil || answer.Text != title || refused == 0 {
				t.Fatalf("got %+v, %v after %d refusals", answer, err, refused)
			}
			body := string(b.posts()[0].Body)
			if c.want == "" && strings.Contains(body, `"max_`) || !strings.Contains(body, c.want) {
				t.Errorf("it sent %s", body)
			}
			if got := b.asked(); c.over == "" && got != "R" {
				t.Errorf("it was asked over %s", got)
			}
		})
	}
}

// A chat with the same model is as long as ever, whatever a server said of the limit.
func TestCompleteLimitsNoChat(t *testing.T) {
	yes := fake.Reply{fake.Text(title)}
	named := fake.HTTPError{Status: 400, Body: `{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens: 1024 > 1010, which is the maximum"}}`}
	for name, steps := range map[string][]fake.Step{"it is taken": {yes, yes}, "it is refused": {named, yes, yes}} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, steps...)
			b.silent(all)
			before := b.loaf()
			_, err := b.complete("loaf")
			b.must(err)
			if after := b.loaf(); after.Limits != before.Limits {
				t.Errorf("the limits were %+v and are %+v", before.Limits, after.Limits)
			}
			chat := b.createSilent("high")
			chat.say("Bake")
			chat.ends(1)
			if body := string(b.last().Body); !strings.Contains(body, `"max_tokens":32000,`) {
				t.Errorf("the chat sent %s", body)
			}
		})
	}
}

// What the server refuses is found out once, and helps the next one. The first of the
// two finds the API too.
func TestCompleteLearns(t *testing.T) {
	yes := fake.Reply{fake.Text(title)}
	b := newBakery(t, nil, yes, yes)
	b.elsewhere(APIChat, nil)
	b.edit(func(c *Connection) { c.Models = map[string]Said{"loaf": {Efforts: []string{"low", "high"}}} })
	for range 2 {
		answer, err := b.complete("loaf")
		if err != nil || answer.Text != title {
			t.Fatalf("got %+v, %v", answer, err)
		}
	}
	if got := b.asked(); got != "RMCCC" {
		t.Errorf("it was asked over %s", got)
	}
	if got := b.efforts(); !strings.HasSuffix(got, "|low|-|high") {
		t.Errorf("the efforts were %q", got)
	}
	b.leavesNothing()
}

func TestCompleteEnds(t *testing.T) {
	b := newBakery(t, nil, overloaded, overloaded)
	b.time.stop()
	// end is called while it waits for its next try.
	during := func(end func(cancel func()), want error) {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		waits := len(b.time.asked())
		failed := make(chan error, 1)
		go func() {
			_, err := b.Complete(ctx, "work", "baker-1", titled, opening)
			failed <- err
		}()
		for len(b.time.asked()) == waits {
			select {
			case err := <-failed:
				t.Fatalf("it ended at once: %v", err)
			default:
			}
		}
		end(cancel)
		if err := <-failed; !errors.Is(err, want) {
			t.Errorf("got %v, want %v", err, want)
		}
	}
	during(func(cancel func()) { cancel() }, context.Canceled)
	during(func(func()) { b.must(b.Close(t.Context())) }, ErrClosed)
	if _, err := b.complete("baker-1"); !errors.Is(err, ErrClosed) {
		t.Errorf("after Close: %v", err)
	}
	b.leavesNothing()
}

func TestAPanicEndsACompletion(t *testing.T) {
	b := newBakery(t, func(c *Config) {
		c.HTTP = &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodPost {
				panic("the oven, " + opening)
			}
			return http.DefaultTransport.RoundTrip(r)
		})}
	})
	if _, err := b.complete("baker-1"); !errors.Is(err, errFault) {
		t.Errorf("got %v", err)
	}
	b.leavesNothing()
}

func TestCompleteOnAPlan(t *testing.T) {
	b, o := planned(t, fake.Reply{fake.Text(title)})
	o.Do(func() { o.NoTools = true })
	o.Expire(false) // so the sign-in is renewed on the way
	answer, err := b.Complete(t.Context(), plan, "baker-1", titled, opening)
	if err != nil || answer.Text != title {
		t.Errorf("got %+v, %v", answer, err)
	}
	requests := o.API.Requests()
	if body := string(requests[len(requests)-1].Body); !strings.Contains(body, `"effort":"low"`) || !strings.Contains(body, titled) || !strings.Contains(body, opening) {
		t.Errorf("it sent %s", body)
	}
	b.leavesNothing()

	b.must(b.SignOutChatGPT(t.Context(), plan))
	_, err = b.Complete(t.Context(), plan, "baker-1", titled, opening)
	if e, ok := errors.AsType[*Error](err); !ok || e.Kind != KindNoKey {
		t.Errorf("signed out: %v", err)
	}
	if n := len(b.posts()); n != 0 { // the other connection is no way out
		t.Errorf("another connection was asked %d times", n)
	}
}

func TestCompleteWithoutAKey(t *testing.T) {
	memory := &keys.Memory{}
	b := bakeryWithKeys(t, memory, nil)
	memory.Broken(t)
	_, err := b.again().Complete(t.Context(), "work", "baker-1", titled, opening)
	if e, ok := errors.AsType[*Error](err); !ok || e.Kind != KindKeyStore {
		t.Errorf("got %v", err)
	}
	if n := len(b.posts()); n != 0 {
		t.Errorf("%d requests were sent", n)
	}
}
