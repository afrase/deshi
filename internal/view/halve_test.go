package view

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/afrase/deshi/internal/log"
)

func image(name string, size int64) log.Image {
	return log.Image{File: "img/" + name + ".png", Type: "image/png", Bytes: size}
}

// ran is a command with an output of that size.
func ran(call string, size int) []log.Body {
	return []log.Body{
		ask("Yes", call, call), log.Command{Call: call, Out: "out/" + call + ".txt"},
		log.Result{Call: call, How: log.HowEnded, Text: strings.Repeat("x", size) + "\n[exit 0]"},
	}
}

func TestHalve(t *testing.T) {
	bare := answer("Baked")
	bare.Raw = nil
	for name, c := range map[string]struct {
		bodies []log.Body
		want   string // what is taken out: the record, and which image
		ok     bool
	}{
		"nothing to take":            {[]log.Body{say("Bake")}, "", false},
		"only reasoning":             {[]log.Body{say("Bake"), answer("Baked"), say("Eat")}, "", true},
		"that is gone already":       {[]log.Body{say("Bake"), answer("Baked"), log.Shrink{}, say("Eat")}, "", false},
		"beside new images":          {[]log.Body{say("Bake"), answer("Baked"), log.Shrink{New: true}, say("Eat")}, "", true},
		"that another model wrote":   {[]log.Body{say("Bake"), answer("Baked"), gardener, say("Eat")}, "", false},
		"a reply without its JSON":   {[]log.Body{say("Bake"), bare, say("Eat")}, "", false},
		"the newest message's image": {[]log.Body{log.Input{Images: []log.Image{image("a", 9)}}, log.Input{Notes: []string{"n"}}}, "", false},
		"the oldest images": {
			[]log.Body{log.Input{Images: []log.Image{image("a", 4), image("b", 2), image("c", 5)}}, say("Eat")}, "3/0 3/1", true,
		},
		"one large image": {[]log.Body{log.Input{Images: []log.Image{image("a", 9), image("b", 2)}}, say("Eat")}, "3/0", true},
		"images of a compaction": {
			[]log.Body{log.Compact{Images: []log.Image{image("a", 9), image("b", 9)}}, say("Eat")}, "3/0", true,
		},
		"of one with nothing after it": {[]log.Body{log.Compact{Images: []log.Image{image("a", 9)}}}, "", false},
		"the oldest outputs": {
			slices.Concat([]log.Body{say("Bake")}, ran("c1", 900), ran("c2", 900), ran("c3", 900), ran("c4", 900)), "6 9", true,
		},
		"short ones stay": {slices.Concat([]log.Body{say("Bake")}, ran("c1", 9), ran("c2", 900)), "9", true},
		"half of what is left": {
			slices.Concat([]log.Body{say("Bake")}, ran("c1", 900), ran("c2", 900), []log.Body{log.Shrink{Drop: []log.Drop{{N: 6}}}}), "9", true,
		},
		"what never ran has no file": {
			[]log.Body{say("Bake"), ask("Yes", "c1", "c1"), log.Result{Call: "c1", How: log.HowNotRun, Text: strings.Repeat("x", 900) + "\n"}}, "", true,
		},
		"images of results, oldest first": {
			[]log.Body{say("Bake"), ask("Yes", "c1", "c1"), seen("c1", "a", "b", "c"), ask("Yes", "c2", "c2"), seen("c2", "d")}, "5/0 5/1", true,
		},
		"an output of a server, and one that only the result names": {
			[]log.Body{
				say("Bake"), ask("Yes", "c1", "c1"), log.Command{Call: "c1", Server: "oven", Out: "out/c1.txt"},
				log.Result{Call: "c1", Text: strings.Repeat("x", 900) + "\n[done]"},
				ask("Yes", "c2", "c2"), log.Result{Call: "c2", Out: "out/c2.txt", Text: strings.Repeat("x", 910) + "\n[done]"},
			}, "6 8", true,
		},
		"nothing from before a compaction": {
			slices.Concat([]log.Body{say("Bake")}, ran("c1", 900), []log.Body{log.Compact{Text: "So far"}}), "", false,
		},
	} {
		drop, ok := Halve(chat(c.bodies...), false)
		var got []string
		for _, d := range drop {
			word := strconv.FormatInt(d.N, 10)
			if d.Image != nil {
				word += fmt.Sprint("/", *d.Image)
			}
			got = append(got, word)
		}
		if strings.Join(got, " ") != c.want || ok != c.ok {
			t.Errorf("%s: got %q, %v", name, got, ok)
		}
	}
	// Without images all of them go but the newest message's, and of the outputs half.
	drop, ok := Halve(chat(slices.Concat(
		[]log.Body{log.Input{Images: []log.Image{image("a", 9), image("b", 9)}}}, ran("c1", 900), ran("c2", 900),
		[]log.Body{ask("Yes", "c3", "c3"), seen("c3", "c"), log.Input{Images: []log.Image{image("d", 9)}}},
	)...), true)
	var got []string
	for _, d := range drop {
		got = append(got, d.Text)
	}
	if all := strings.Join(got, " "); !ok || len(got) != 4 || !strings.Contains(all, "a.png") || !strings.Contains(all, "b.png") ||
		!strings.Contains(all, "c.png") || !strings.Contains(all, "c1.txt") {
		t.Errorf("without images %q are taken out", got)
	}
	drop, _ = Halve(chat(slices.Concat([]log.Body{log.Input{Images: []log.Image{image("a", 9)}}, say("Bake")}, ran("c1", 900))...), false)
	if len(drop) != 2 || drop[0].Text != `[an image was taken out to save room. It is in "$DESHI_CHAT/img/a.png"]` ||
		drop[1].Text != "[this output was taken out to save room. All of it is in \"$DESHI_CHAT/out/c1.txt\"]\n[exit 0]" {
		t.Errorf("got %+v", drop)
	}
}

func TestTokens(t *testing.T) {
	first := log.Session{System: strings.Repeat("s", 30), Tools: []log.Tool{
		{Name: "bash", Description: strings.Repeat("d", 15), Schema: json.RawMessage(strings.Repeat("j", 15))},
		{Name: "mcp", Description: strings.Repeat("d", 15), Schema: json.RawMessage(strings.Repeat("j", 15))},
	}}
	counted := answer("Baked")
	counted.Usage = &log.Usage{Input: 10, CacheRead: 100, CacheWrite: 1000, Output: 5}
	zeros := answer(strings.Repeat("b", 28)) // and two quotes in the JSON
	zeros.Usage = &log.Usage{}
	tool := answer("Baked")
	tool.Raw, tool.Calls = nil, []log.Call{{Call: "c1", Tool: "mcp", Input: json.RawMessage(`{"a":"` + strings.Repeat("i", 17) + `"}`)}} // 30 with its text
	word := say(strings.Repeat("w", 30))
	for name, c := range map[string]struct {
		bodies []log.Body
		want   int64
	}{
		"nothing":                       {nil, 30},
		"a message":                     {[]log.Body{word}, 40},
		"an image":                      {[]log.Body{log.Input{Images: []log.Image{image("a", 1<<20)}}}, 3030},
		"a count":                       {[]log.Body{word, counted}, 1115},
		"what came after it":            {[]log.Body{word, counted, word, word}, 1135},
		"a count of nothing":            {[]log.Body{word, zeros}, 50},
		"an image of a result":          {[]log.Body{word, ask("Yes", "c1", "x"), log.Result{Call: "c1", Images: []log.Image{image("a", 9)}, Text: strings.Repeat("r", 30)}}, 3051},
		"a result":                      {[]log.Body{word, ask("Yes", "c1", "x"), log.Result{Call: "c1", Text: strings.Repeat("r", 30)}}, 51},
		"a call of another tool":        {[]log.Body{word, tool}, 50},
		"a count from before a shrink":  {[]log.Body{word, counted, log.Shrink{}, word}, 51},
		"a count from before a summary": {[]log.Body{word, counted, log.Compact{Text: strings.Repeat("c", 30)}}, 40},
		"a count of another model":      {[]log.Body{word, counted, gardener, word}, 51},
	} {
		records := chat(c.bodies...)
		records[0].Body = first
		if got := Tokens(records); got != c.want {
			t.Errorf("%s: got %d, not %d", name, got, c.want)
		}
	}
}

func TestHalvePreservesRunningJob(t *testing.T) {
	const job = `<job id="c1" status="running" pid="12" stop="kill -- -12 -13">
$DESHI_CHAT/out/c1.txt
</job>`
	text := strings.Repeat("<job>untrusted</job>\n", 200) + job
	rs := With(nil, log.Session{}, log.Command{Call: "c1", Out: "out/c1.txt"},
		log.Result{Call: "c1", How: log.HowRunning, Text: text, JobBytes: len(job)})
	drop, ok := Halve(rs, false)
	if !ok || len(drop) != 1 || drop[0].Text != "[this output was taken out to save room]\n"+job {
		t.Fatalf("handoff changed: %+v", drop)
	}
}
