package view

import (
	"fmt"
	"strings"
	"testing"

	"github.com/afrase/deshi/internal/log"
)

func TestUnseen(t *testing.T) {
	asks, sees := ask("Yes", "c1", "x"), seen("c1", "a", "b")
	first := log.Drop{N: 5, Image: new(0), Text: "[a]"}
	cutThinking, cutText := log.Reply{Cut: true, Thinking: "Hm"}, log.Reply{Cut: true, Text: "It is"}
	for name, c := range map[string]struct {
		bodies []log.Body
		want   string
	}{
		"the user's own":           {[]log.Body{log.Input{Text: "Look", Images: []log.Image{image("a", 9)}}}, ""},
		"two of a result":          {[]log.Body{say("Bake"), asks, sees}, "5/0 5/1"},
		"with a message behind it": {[]log.Body{say("Bake"), asks, sees, log.Input{Text: "And?", Images: []log.Image{image("c", 9)}}}, "5/0 5/1"},
		"one is out already":       {[]log.Body{say("Bake"), asks, sees, log.Shrink{New: true, Drop: []log.Drop{first}}}, "5/1"},
		"a reply has seen them":    {[]log.Body{say("Bake"), asks, sees, answer("Nice")}, ""},
		"but not the next ones":    {[]log.Body{say("Bake"), asks, sees, ask("Yes", "c2", "y"), seen("c2", "c")}, "7/0"},
		"the start of a reply has": {[]log.Body{say("Bake"), asks, sees, cutText}, ""},
		"or perhaps not":           {[]log.Body{say("Bake"), asks, sees, cutThinking}, "5/0 5/1"},
		"a rewind brings it back":  {[]log.Body{say("Bake"), asks, sees, answer("Nice"), log.Rewind{To: 5}}, "5/0 5/1"},
		"a compaction":             {[]log.Body{say("Bake"), asks, sees, log.Compact{Text: "So far"}}, ""},
	} {
		var got []string
		for _, d := range Unseen(chat(c.bodies...)) {
			got = append(got, fmt.Sprintf("%d/%d", d.N, *d.Image))
			if !strings.HasPrefix(d.Text, `[the server did not take this image. It is in "$DESHI_CHAT/img/`) {
				t.Errorf("%s: the text is %s", name, d.Text)
			}
		}
		if got := strings.Join(got, " "); got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}
