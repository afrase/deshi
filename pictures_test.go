package deshi

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
)

func badRequest(message string) fake.Step {
	return fake.HTTPError{Status: 400, Body: `{"type":"error","error":{"type":"invalid_request_error","message":"` + message + `"}}`}
}

// shown is a chat that ended when a call had just given two pictures.
func (b *bakery) shown() *chat {
	b.t.Helper()
	b.server.Add(fake.Reply{fake.Thinking("Hm"), fake.Command{Command: "echo rye"}}, fake.Reply{fake.Text("Rye.")})
	first := b.create()
	first.asks("Bake")
	var bodies []log.Body
	for _, r := range readLog(b.t, first.dir)[2:] {
		if result, ok := r.Body.(log.Result); ok {
			result.Images = []log.Image{{File: "img/a.png", Type: "image/png", Bytes: 3000}, {File: "img/b.png", Type: "image/png", Bytes: 3000}}
			bodies = append(bodies, result)
			break
		}
		bodies = append(bodies, r.Body)
	}
	c := b.written(bodies...)
	for _, name := range []string{"a", "b"} {
		b.must(os.WriteFile(filepath.Join(c.dir, "img", name+".png"), []byte(strings.Repeat(name, 3000)), 0o600))
	}
	return c
}

// How a picture and the model's thinking are written in a request, over any API.
var (
	aPicture = regexp.MustCompile(`"type":"(image|input_image|image_url)"`)
	aThought = regexp.MustCompile(`"(signature|encrypted_content|data)":"fake`)
)

// looks says for each request how many pictures it had, and T if there was
// thinking in the chat.
func looks(posts []fake.Request) string {
	var all []string
	for _, r := range posts {
		look := strconv.Itoa(len(aPicture.FindAll(r.Body, -1)))
		if aThought.Match(r.Body) {
			look += "T"
		}
		all = append(all, look)
	}
	return strings.Join(all, " ")
}

// Pictures of a call that the server doesn't take don't block the chat, and no
// reasoning is lost with them.
func TestRefusedPictures(t *testing.T) {
	image, what, yes := badRequest("This model takes no image input"), badRequest("what?"), fake.Reply{fake.Text("Yes.")}
	tooBig, oh := fake.HTTPError{Status: 413, Body: "too large"}, fake.HTTPError{Status: 500, Body: "oh"}
	for name, c := range map[string]struct {
		steps  []fake.Step
		want   string // what the requests had
		shrink string // what was logged: how many images each took out, N for new ones
		kind   ErrorKind
	}{
		"they are taken":             {[]fake.Step{yes}, "2T", "", ""},
		"named":                      {[]fake.Step{image, yes}, "2T 0T", "N2", ""},
		"in odd words":               {[]fake.Step{what, yes}, "2T 0T", "N2", ""},
		"by a gateway":               {append(slices.Repeat([]fake.Step{oh}, 8), yes), "2T 2T 2T 2T 2T 2T 2T 2T 0T", "N2", ""},
		"busy in between":            {[]fake.Step{what, overloaded, yes}, "2T 0T 0T", "N2", ""},
		"they were not it":           {[]fake.Step{what, what, yes}, "2T 0T 1", "1", ""},
		"they were not all":          {[]fake.Step{image, what, yes}, "2T 0T 0", "N2 0", ""},
		"known only after the guess": {[]fake.Step{what, image, yes}, "2T 0T 0", "N2 0", ""},
		"the size":                   {[]fake.Step{tooBig, yes}, "2T 1", "1", ""},
		"the size and the rest":      {[]fake.Step{tooBig, image, yes}, "2T 1 0", "N1 1", ""},
		"money":                      {slices.Repeat([]fake.Step{badRequest("You have reached your limit")}, 4), "2T 0T 1 0", "", KindRefused},
		"it began to answer":         {[]fake.Step{fake.Reply{fake.Text("Ye"), fake.StreamError{Type: "invalid_request_error", Message: "image"}}, yes}, "2T 1", "1", ""},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil)
			chat := b.shown()
			before := len(b.posts())
			b.server.Add(c.steps...)
			chat.say("Look")
			if end := chat.ends(2); (end.How == "done") != (c.kind == "") || end.Error != nil && end.Error.Kind != c.kind {
				t.Errorf("it ended as %+v, %v", end, end.Error)
			}
			if got := looks(b.posts()[before:]); got != c.want {
				t.Errorf("the requests had %s, not %s", got, c.want)
			}
			b.server.Add(yes, yes)
			chat.asks("And now?")
			posts := b.posts()
			last := strings.Fields(c.want)
			want := last[len(last)-1]
			if c.kind != "" { // nothing has changed
				want = last[0]
			}
			if got := looks(posts[len(posts)-1:]); got != want {
				t.Errorf("then a request had %s, not %s", got, want)
			}
			// It stays so in a fork, and nothing in front of it is another.
			fork := chat.fork(0, "")
			fork.asks("And here?")
			if changed := b.server.Changed(); slices.Max(append(changed, 0)) > before+len(c.steps)+1 || c.kind == "" && slices.Contains(changed, before+len(c.steps)+1) {
				t.Errorf("these requests change what was sent before: %v", changed)
			}
			var got []string
			for _, e := range chat.closeAndCompare() {
				if s, ok := e.Body.(Shrunk); ok {
					which := ""
					if s.New {
						which = "N"
					}
					got = append(got, which+strconv.Itoa(s.Images))
					if s.Before <= s.After || s.After == 0 || s.Outputs != 0 || s.Why == "" {
						t.Errorf("the event is %+v", s)
					}
				}
			}
			if got := strings.Join(got, " "); got != c.shrink {
				t.Errorf("logged is %q, not %q", got, c.shrink)
			}
			if text := string(posts[len(posts)-1].Body); strings.Contains(c.shrink, "N") !=
				strings.Contains(text, `[the server did not take this image. It is in \"$DESHI_CHAT/img/b.png\"]`) {
				t.Errorf("the model gets %s", text)
			}
		})
	}
}

// A gateway may take neither pictures nor the thinking that comes back, and say
// neither. Leaving out only one of them is no help then.
func TestPicturesAndThinkingRefused(t *testing.T) {
	for status, want := range map[int]string{500: "0 " + strings.Repeat("1T ", 8) + "0T 1 0 0", 400: "0 1T 0T 1 0 0"} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			var sent []fake.Request
			b := newBakery(t, func(c *Config) {
				c.HTTP = &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
					if r.Method != http.MethodPost {
						return http.DefaultTransport.RoundTrip(r)
					}
					body, err := io.ReadAll(r.Body)
					if err != nil {
						return nil, err
					}
					sent = append(sent, fake.Request{Body: body})
					r.Body = io.NopCloser(bytes.NewReader(body))
					if strings.ContainsAny(looks(sent[len(sent)-1:]), "1T") {
						return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("what?")), Request: r}, nil
					}
					return http.DefaultTransport.RoundTrip(r)
				})}
			}, fake.Reply{fake.Thinking("Hm"), uses(`{"server":"oven","tool":"clean","arguments":{}}`)}, fake.Reply{fake.Text("Clean.")}, fake.Reply{fake.Text("Yes.")})
			b.silent(all)
			c := b.createSilent("max")
			c.Serve(newOven(func(context.Context, string) (ToolResult, error) {
				return ToolResult{Images: []Image{png("loaf")}}, nil
			}))
			c.asks("Look")
			c.asks("And now?") // it stays so
			if got := looks(sent); got != want {
				t.Errorf("the requests had %s, not %s", got, want)
			}
			c.closeAndCompare()
		})
	}
}

// A question on top of such a chat finds the same way, and leaves no trace.
func TestAskWithRefusedPictures(t *testing.T) {
	image, what, yes := badRequest("This model takes no image input"), badRequest("what?"), fake.Reply{fake.Text("Yes.")}
	for name, c := range map[string]struct {
		steps []fake.Step
		want  string
	}{
		"named":            {[]fake.Step{image, yes}, "2T 0T"},
		"in odd words":     {[]fake.Step{what, yes}, "2T 0T"},
		"they were not it": {[]fake.Step{what, what, yes}, "2T 0T 1"},
		"asked once more":  {[]fake.Step{what, fake.Reply{fake.Command{Command: "touch never"}}, what, yes}, "2T 0T 0T 0"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil)
			chat := b.shown()
			before := len(b.posts())
			was := len(readLog(t, chat.dir))
			b.server.Add(c.steps...)
			if a, err := chat.Ask(t.Context(), "Well?"); err != nil || a.Text != "Yes." {
				t.Errorf("got %+v, %v", a, err)
			}
			if got := looks(b.posts()[before:]); got != c.want {
				t.Errorf("the requests had %s, not %s", got, c.want)
			}
			if now := len(readLog(t, chat.dir)); now != was {
				t.Errorf("the log has %d records, and had %d", now, was)
			}
		})
	}
}

// What is left out after each refusal of a model that may take no field
// either, one after the other. P are the new pictures, T the thinking and E the
// effort.
func TestPicturesAndFields(t *testing.T) {
	const limit = 10_000
	unsure := log.Options{Model: "bakery/image-loaf", Adaptive: true, Unsure: true, Effort: "high", Window: limit}
	type said struct {
		words  string
		tokens int64
	}
	says := func(words ...string) []said {
		var all []said
		for _, w := range words {
			all = append(all, said{w, 1})
		}
		return all
	}
	for name, c := range map[string]struct {
		said []said
		want string // what is still sent after each, and no where nothing could be left out
	}{
		"images":              {says("an Image_url is unknown", "what?"), "TE, E"},
		"the model's name":    {says("image-loaf: effort is unknown"), "PT"},
		"a field is named":    {says("thinking is unknown", "images are too", "what?"), "PE, E, -"},
		"nothing is named":    {says("what?", "what?", "what?", "what?"), "TE, PE, P, PTE no"},
		"a field after that":  {says("what?", "effort is unknown", "what?"), "TE, PT, P"},
		"images after that":   {says("what?", "no image", "what?"), "TE, E, -"},
		"too big":             {[]said{{"what?", limit + 1}}, "PTE no, too big"},
		"too big, and images": {[]said{{"no image", limit + 1}, {"no image", limit + 1}}, "TE, TE no, too big"},
	} {
		records := with(nil, log.Session{}, unsure, log.Input{Text: "Bake"}, log.Reply{Calls: []log.Call{{Call: "c1"}}},
			log.Result{Call: "c1", Images: []log.Image{{File: "img/a.png"}}}, unsure)
		a := newAttempt(unsure)
		var got []string
		for _, s := range c.said {
			failure := &log.Error{Status: 400, Kind: string(KindRefused), Message: s.words}
			ok := a.leaveOut(records, nil, failure, 7, s.tokens)
			sent := ""
			if len(a.pictures(records, nil)) > 0 {
				sent += "P"
			}
			if a.options.Adaptive {
				sent += "T"
			}
			if a.options.Effort != "" {
				sent += "E"
			}
			if sent == "" {
				sent = "-"
			}
			if !ok {
				sent += " no"
			}
			if failure.Kind == string(KindTooBig) {
				sent += ", too big"
			}
			got = append(got, sent)
		}
		if got := strings.Join(got, ", "); got != c.want {
			t.Errorf("%s: got %s, want %s", name, got, c.want)
		}
	}
}
