package view

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/afrase/deshi/internal/log"
)

var (
	baker    = log.Options{API: "messages", URL: "https://api.example", Model: "baker-1"}
	gardener = log.Options{API: "chat", URL: "http://shed.example", Model: "gardener-1"}
)

func by(o log.Options) log.By { return log.By{o.API, o.URL, o.Model} }

// chat numbers the bodies, after a first line and the pick of the baker.
func chat(bodies ...log.Body) []log.Record {
	var records []log.Record
	for _, b := range append([]log.Body{log.Session{ID: "a", System: "You bake."}, baker}, bodies...) {
		records = append(records, log.Record{N: int64(len(records) + 1), Body: b})
	}
	return records
}

func say(text string) log.Input { return log.Input{Text: text} }

func answer(text string) log.Reply {
	return log.Reply{By: by(baker), Stop: log.StopEnd, Text: text, Raw: json.RawMessage(`"` + text + `"`)}
}

// ask is a reply with a command. Its raw form is its text and the id.
func ask(text, call, id string) log.Reply {
	r := answer(text)
	r.Stop = log.StopToolUse
	r.Calls = []log.Call{{Call: call, ID: id, Command: "do " + call}}
	return r
}

func done(call string) log.Result {
	return log.Result{Call: call, How: log.HowEnded, Text: call + " done"}
}

// seen is a result with images.
func seen(call string, names ...string) log.Result {
	r := done(call)
	for _, name := range names {
		r.Images = append(r.Images, image(name, 9))
	}
	return r
}

// lines writes a request down, a line to a message.
func lines(t *testing.T, records []log.Record) string {
	t.Helper()
	req, err := Build(records)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range req.Messages {
		words := []string{"user:"}
		if m.Reply != nil {
			words = replyWords(*m.Reply)
		}
		for _, r := range m.Results {
			words = append(words, r.ID+"="+r.Text)
		}
		for _, p := range m.Parts {
			if p.Image != nil {
				words = append(words, "<"+p.Image.File+">")
			} else {
				words = append(words, "["+p.Text+"]")
			}
		}
		out = append(out, strings.Join(words, " "))
	}
	return strings.Join(out, "\n")
}

func replyWords(r Reply) []string {
	words := []string{"model:"}
	if r.Raw != nil {
		words = append(words, "raw", string(r.Raw))
	} else {
		words = append(words, "["+r.Text+"]")
	}
	if r.NoReasoning {
		words = append(words, "no reasoning")
	}
	for _, c := range r.Calls {
		word := c.ID + ":" + c.Command
		if c.Tool != log.Bash {
			word += c.Tool + string(c.Input)
		}
		if c.Wait > 0 {
			word += fmt.Sprintf("(wait %d)", c.Wait)
		}
		if c.Bad {
			word += "(bad)"
		}
		words = append(words, word)
	}
	return words
}

func TestBuild(t *testing.T) {
	picture := log.Input{
		Notes: []string{"<note>n</note>"}, Files: []log.File{{Path: "/src/AGENTS.md", Text: "Use rye."}},
		Images: []log.Image{{File: "img/a.png"}, {File: "img/b.png"}}, Text: "Like this",
	}
	refused := ask("No", "c1", "x1")
	refused.Stop = log.StopRefusal
	cut := log.Reply{By: by(baker), Cut: true, Text: "Half a"}
	elsewhere, otherAPI := baker, baker
	elsewhere.URL, otherAPI.API = "http://shed.example", "chat"
	waits := ask("Yes", "c1", "x1")
	waits.Calls[0].Wait = 5
	tools := ask("Try", "", "")
	tools.Calls = []log.Call{
		{Call: "c1", ID: "x1", Tool: "mcp", Input: json.RawMessage(`{"server":"oven"}`)},
		{Call: "c2", ID: "x2", Tool: "mcp", Bad: "["}, {Call: "c3", ID: "x3", Tool: "show", Input: json.RawMessage(`{}`)},
	}
	bad := ask("Try", "c1", "x1")
	bad.Calls[0] = log.Call{Call: "c1", ID: "x1", Bad: `{"comm`}

	for name, c := range map[string]struct {
		bodies []log.Body
		want   string
	}{
		"a turn": {
			[]log.Body{
				log.Turn{Turn: 1}, say("Bake"), log.Request{}, ask("Yes", "c1", "x1"), log.Command{Call: "c1"}, done("c1"),
				log.Request{}, answer("Baked"), log.End{}, log.Turn{Turn: 2}, say("Thanks"),
			},
			"user: [Bake]\nmodel: raw \"Yes\" x1:do c1\nuser: x1=c1 done\nmodel: raw \"Baked\"\nuser: [Thanks]",
		},
		"all that an input has, the user's words last": {
			[]log.Body{picture},
			`user: [<note>n</note>] [<note kind="instructions" file="/src/AGENTS.md">Use rye.</note>] <img/a.png> <img/b.png> [Like this]`,
		},
		"a message in the middle comes after the results": {
			[]log.Body{say("Bake"), ask("Yes", "c1", "x1"), say("Rye!"), done("c1"), log.Input{Notes: []string{"n"}}},
			"user: [Bake]\nmodel: raw \"Yes\" x1:do c1\nuser: x1=c1 done [Rye!] [n]",
		},
		"void, empty and refused replies are left out": {
			[]log.Body{
				say("Bake"), log.Request{}, log.Void{}, answer(" \n"), refused, log.Result{Call: "c1", How: log.HowNotRun}, say("Please"),
			},
			"user: [Bake] [Please]",
		},
		"a cut reply has only its text": {
			[]log.Body{say("Bake"), cut, say("Go on")},
			"user: [Bake]\nmodel: [Half a]\nuser: [Go on]",
		},
		"bad arguments": {
			[]log.Body{say("Bake"), bad, done("c1")},
			"user: [Bake]\nmodel: raw \"Try\" x1:(bad)\nuser: x1=c1 done",
		},
		"images of results come after all of them": {
			[]log.Body{say("Bake"), tools, seen("c1", "a", "b"), done("c2"), seen("c3", "c"), say("Rye!"), log.Shrink{New: true, Drop: []log.Drop{{N: 5, Image: new(1), Text: "[b]"}}}},
			"user: [Bake]\nmodel: raw \"Try\" x1:mcp{\"server\":\"oven\"} x2:mcp(bad) x3:show{}\n" +
				"user: x1=c1 done x2=c2 done x3=c3 done <img/a.png> [[b]] <img/c.png> [Rye!]",
		},
		"another tool, and one that was made up": {
			[]log.Body{say("Bake"), tools, done("c1"), done("c2"), done("c3")},
			"user: [Bake]\nmodel: raw \"Try\" x1:mcp{\"server\":\"oven\"} x2:mcp(bad) x3:show{}\nuser: x1=c1 done x2=c2 done x3=c3 done",
		},
		"their plain version": {
			[]log.Body{say("Bake"), tools, done("c1"), done("c2"), done("c3"), gardener},
			"user: [Bake]\nmodel: [Try] c1:mcp{\"server\":\"oven\"} c2:mcp(bad) c3:show{}\nuser: c1=c1 done c2=c2 done c3=c3 done",
		},
		"another model gets the plain version, with our ids": {
			[]log.Body{say("Bake"), ask("Yes", "c1", "x/1!"), done("c1"), answer("Baked"), gardener, say("Plant")},
			"user: [Bake]\nmodel: [Yes] c1:do c1\nuser: c1=c1 done\nmodel: [Baked]\nuser: [Plant]",
		},
		"so does the same model at another address": {
			[]log.Body{say("Bake"), answer("Baked"), elsewhere, say("Slice")},
			"user: [Bake]\nmodel: [Baked]\nuser: [Slice]",
		},
		"and by another API": {
			[]log.Body{say("Bake"), answer("Baked"), otherAPI, say("Slice")},
			"user: [Bake]\nmodel: [Baked]\nuser: [Slice]",
		},
		"a call keeps its wait": {
			[]log.Body{say("Bake"), waits, done("c1"), gardener},
			"user: [Bake]\nmodel: [Yes] c1:do c1(wait 5)\nuser: c1=c1 done",
		},
		"and the first one its own again": {
			[]log.Body{
				say("Bake"), ask("Yes", "c1", "x1"), done("c1"), answer("Baked"), gardener, say("Plant"),
				log.Reply{By: by(gardener), Text: "Planted", Raw: json.RawMessage(`{}`)}, baker, say("Slice"),
			},
			"user: [Bake]\nmodel: raw \"Yes\" x1:do c1\nuser: x1=c1 done\nmodel: raw \"Baked\"\nuser: [Plant]\nmodel: [Planted]\nuser: [Slice]",
		},
		"a server may use an id again": {
			[]log.Body{say("Bake"), ask("1", "c1", "x"), done("c1"), ask("2", "c2", "x"), done("c2")},
			"user: [Bake]\nmodel: raw \"1\" x:do c1\nuser: x=c1 done\nmodel: raw \"2\" x:do c2\nuser: x=c2 done",
		},
		"a shrink": {
			[]log.Body{
				picture, ask("Yes", "c1", "x1"), done("c1"), // 3, 4, 5
				log.Shrink{Drop: []log.Drop{{N: 3, Image: new(1), Text: "[img/b.png]"}, {N: 5, Text: "[out/c1.txt]"}}},
				ask("More", "c2", "x2"), done("c2"),
			},
			`user: [<note>n</note>] [<note kind="instructions" file="/src/AGENTS.md">Use rye.</note>] <img/a.png> [[img/b.png]] [Like this]` +
				"\nmodel: raw \"Yes\" no reasoning x1:do c1\nuser: x1=[out/c1.txt]\nmodel: raw \"More\" x2:do c2\nuser: x2=c2 done",
		},
		"a compaction, and a shrink before it": {
			[]log.Body{
				say("Bake"), ask("Yes", "c1", "x1"), done("c1"), log.Shrink{Drop: []log.Drop{{N: 5, Text: "-"}}},
				log.Compact{Text: "So far"}, answer("On"), say("Go"),
			},
			"user: [So far]\nmodel: raw \"On\"\nuser: [Go]",
		},
		"all that a compaction has, and a shrink after it": {
			[]log.Body{
				say("Bake"),
				log.Compact{Text: "So far", Files: picture.Files, Images: picture.Images}, // 4
				log.Shrink{Drop: []log.Drop{{N: 4, Image: new(0), Text: "[img/a.png]"}}},
			},
			`user: [<note kind="instructions" file="/src/AGENTS.md">Use rye.</note>] [[img/a.png]] <img/b.png> [So far]`,
		},
		"a rewind to before a message": {
			[]log.Body{say("Bake"), answer("Baked"), say("Eat"), answer("Eaten"), log.Rewind{To: 4}, say("Slice")},
			"user: [Bake]\nmodel: raw \"Baked\"\nuser: [Slice]",
		},
		"a rewind is undone": {
			[]log.Body{
				say("Bake"), answer("Baked"), log.Rewind{To: 2}, log.Rewind{To: 4, Undo: true}, say("Eat"),
			},
			"user: [Bake]\nmodel: raw \"Baked\"\nuser: [Eat]",
		},
		"a rewind to before a rewind's own part": {
			[]log.Body{
				say("Bake"), answer("Baked"), log.Rewind{To: 2}, say("Plant"), answer("Planted"), // 3 to 7
				say("Water"), log.Rewind{To: 7}, say("Rest"),
			},
			"user: [Plant]\nmodel: raw \"Planted\"\nuser: [Rest]",
		},
		"a rewind to before a compaction and a shrink": {
			[]log.Body{
				say("Bake"), ask("Yes", "c1", "x1"), done("c1"), // 3 to 5
				log.Shrink{Drop: []log.Drop{{N: 5, Text: "-"}}}, log.Compact{Text: "So far"}, answer("On"),
				log.Rewind{To: 5}, say("Go"),
			},
			"user: [Bake]\nmodel: raw \"Yes\" x1:do c1\nuser: x1=c1 done [Go]",
		},
		"a pick outlives a rewind": {
			[]log.Body{say("Bake"), answer("Baked"), gardener, log.Rewind{To: 4}, say("Eat")},
			"user: [Bake]\nmodel: [Baked]\nuser: [Eat]",
		},
		"an unknown kind": {
			[]log.Body{say("Bake"), log.Unknown{Kind: "weather"}},
			"user: [Bake]",
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := lines(t, chat(c.bodies...)); got != c.want {
				t.Errorf("got\n%s\nwant\n%s", got, c.want)
			}
		})
	}
}

func TestBuildNamesTheChat(t *testing.T) {
	first := log.Session{ID: "b", System: "You bake.", Tools: []log.Tool{{Name: "bash"}, {Name: "mcp"}}}
	req, err := Build([]log.Record{{N: 1, Body: first}, {N: 2, Body: say("Bake")}})
	if err != nil {
		t.Fatal(err)
	}
	if req.CacheKey != "b" || req.System != first.System || !reflect.DeepEqual(req.Tools, first.Tools) {
		t.Errorf("got %+v", req)
	}
	// A chat of the first format has one tool.
	first.Tool, first.Tools = log.Tool{Name: "sh"}, nil
	first.First = &log.First{ID: "a"}
	req, err = Build([]log.Record{{N: 1, Body: first}, {N: 2, Body: say("Bake")}})
	if err != nil || req.CacheKey != "a" || len(req.Tools) != 1 || req.Tools[0].Name != "sh" {
		t.Errorf("a fork of an old chat gives %+v, %v", req, err)
	}
}

func TestBuildRefuses(t *testing.T) {
	for name, records := range map[string][]log.Record{
		"nothing":               nil,
		"no first line":         {{N: 1, Body: say("Bake")}},
		"no message":            chat(),
		"a reply at the end":    chat(say("Bake"), answer("Baked")),
		"a reply to nothing":    chat(answer("Baked"), say("Eat")),
		"two replies in a row":  chat(say("Bake"), answer("Baked"), answer("Baked"), say("Eat")),
		"a call left open":      chat(say("Bake"), ask("Yes", "c1", "x1"), say("Eat")),
		"a reply to a call":     chat(say("Bake"), ask("Yes", "c1", "x1"), answer("Baked"), done("c1")),
		"a result too many":     chat(say("Bake"), ask("Yes", "c1", "x1"), done("c1"), done("c1")),
		"a result for no call":  chat(say("Bake"), done("c1")),
		"an input that is void": chat(say("Bake"), answer("Baked"), say(" ")),
	} {
		if req, err := Build(records); err == nil {
			t.Errorf("%s: got %+v", name, req)
		}
	}
}

func TestAnswered(t *testing.T) {
	for name, c := range map[string]struct {
		records []log.Record
		want    string
	}{
		"nothing":         {chat(), "false nothing has been said in the chat yet"},
		"a message":       {chat(say("Bake")), "false <nil>"},
		"a reply":         {chat(say("Bake"), answer("Baked")), "true <nil>"},
		"an empty reply":  {chat(say("Bake"), answer("")), "false <nil>"},
		"a result":        {chat(say("Bake"), ask("Yes", "c1", "x1"), done("c1")), "false <nil>"},
		"a call is open":  {chat(say("Bake"), ask("Yes", "c1", "x1")), "false the call c1 has no result"},
		"a rewound reply": {chat(say("Bake"), answer("Baked"), log.Rewind{To: 3}), "false <nil>"},
	} {
		answered, err := Answered(c.records)
		if got := fmt.Sprint(answered, " ", err); got != c.want {
			t.Errorf("%s: got %s", name, got)
		}
	}
}

func TestNote(t *testing.T) {
	got := Note("instructions", [][2]string{{"file", "/a \"b\"\n<c>&"}}, "x</note>y</ NOTE >z<note>")
	want := `<note kind="instructions" file="/a &quot;b&quot; &lt;c&gt;&">x< /note>y< / NOTE >z<note></note>`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// numbers gives the places of the records.
func numbers(records []log.Record) []int64 {
	var ns []int64
	for _, r := range records {
		ns = append(ns, r.N)
	}
	return ns
}

func TestHistory(t *testing.T) {
	start := func(call string) log.Command { return log.Command{Call: call} }
	running := func(call string) log.Result { return log.Result{Call: call, How: log.HowRunning} }
	left := func(call string) log.Result { return log.Result{Call: call, How: log.HowEnded, Left: true} }
	end := func(call string) log.Ended { return log.Ended{Call: call} }
	server := []log.Body{say("Serve"), ask("Yes", "c1", "x1"), start("c1")} // 3, 4, 5
	from := func(bodies ...log.Body) []log.Body { return slices.Concat(server, bodies) }

	for name, c := range map[string]struct {
		bodies []log.Body
		want   []int64
	}{
		"all of it":                        {from(running("c1"), end("c1")), []int64{1, 2, 3, 4, 5, 6, 7}},
		"without what was rewound":         {from(done("c1"), log.Rewind{To: 2}), []int64{1, 2, 7}},
		"with a server that outlives it":   {from(running("c1"), log.Rewind{To: 2}), []int64{1, 2, 7, 5, 6}},
		"with what a command left behind":  {from(left("c1"), log.Rewind{To: 2}), []int64{1, 2, 7, 5, 6}},
		"and its later end":                {from(running("c1"), log.Rewind{To: 2}, end("c1")), []int64{1, 2, 7, 5, 6, 8}},
		"not with one that had ended":      {from(running("c1"), end("c1"), log.Rewind{To: 2}), []int64{1, 2, 8}},
		"but with what that one left":      {from(running("c1"), log.Ended{Call: "c1", Left: true}, log.Rewind{To: 2}), []int64{1, 2, 8, 5, 6, 7}},
		"nor with an end without a start":  {from(done("c1"), log.Rewind{To: 2}, end("c1")), []int64{1, 2, 7}},
		"with an end that was cut":         {from(running("c1"), say("On"), end("c1"), log.Rewind{To: 6}), []int64{1, 2, 3, 4, 5, 6, 8, 9}},
		"with the pick that was cut":       {from(done("c1"), gardener, baker, log.Rewind{To: 2}), []int64{1, 2, 8, 9}},
		"a server once after two rewinds":  {from(running("c1"), log.Rewind{To: 3}, say("On"), log.Rewind{To: 7}), []int64{1, 2, 3, 7, 5, 6, 9}},
		"after the rewind that counts":     {from(running("c1"), log.Rewind{To: 3}, say("On"), log.Rewind{To: 2}), []int64{1, 2, 9, 5, 6}},
		"a server in its place after undo": {from(running("c1"), log.Rewind{To: 2}, log.Rewind{To: 6, Undo: true}), []int64{1, 2, 3, 4, 5, 6, 8}},
	} {
		if got := numbers(History(chat(c.bodies...))); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v, want %v", name, got, c.want)
		}
	}

	// In a fork the first chat's commands are not ours, whatever they do.
	fork := chat(from(running("c1"), log.Rewind{To: 2})...)
	fork[0].Body = log.Session{ID: "b", From: &log.From{ID: "a", At: 6}}
	if got := numbers(History(fork)); !reflect.DeepEqual(got, []int64{1, 2, 7}) {
		t.Errorf("a fork shows %v", got)
	}
}

// An API that takes images in a result has to know whose they are.
func TestImagesSayWhichResultTheyBelongTo(t *testing.T) {
	images := []log.Image{{File: "img/a.png"}, {File: "img/b.png"}}
	first := 0
	req, err := Build(chat(
		say("Bake"), log.Reply{By: by(baker), Calls: []log.Call{{Call: "c1"}, {Call: "c2"}}},
		log.Result{Call: "c1", Text: "one"}, log.Result{Call: "c2", Text: "two", Images: images}, say("Go on"),
		log.Shrink{New: true, Drop: []log.Drop{{N: 6, Image: &first, Text: "[gone]"}}},
	))
	if err != nil {
		t.Fatal(err)
	}
	want := []Part{{Text: "[gone]", Result: "c2"}, {Image: &images[1], Result: "c2"}, {Text: "Go on"}}
	if got := req.Messages[len(req.Messages)-1].Parts; !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
}

// Of what was taken out depends which reasoning has to go: if it was nothing, the
// server didn't take back any.
func TestWhichReasoningIsLeftOut(t *testing.T) {
	raw := answer("Yes")
	raw.Raw = []byte(`{"role":"assistant","content":"Yes"}`)
	drop := log.Shrink{Drop: []log.Drop{{N: 3, Text: "-"}}}
	for name, c := range map[string]struct {
		shrinks             []log.Body
		noReasoning, forget bool
	}{
		"nothing happened":       {nil, false, false},
		"something was left out": {[]log.Body{drop}, true, false},
		"only the reasoning":     {[]log.Body{log.Shrink{}}, true, true},
		"and then more":          {[]log.Body{log.Shrink{}, drop}, true, true},
		"new images":             {[]log.Body{log.Shrink{New: true}}, false, false},
	} {
		req, err := Build(chat(slices.Concat([]log.Body{say("Bake"), raw}, c.shrinks, []log.Body{say("Thanks"), raw, say("Bye")})...))
		if err != nil {
			t.Fatal(err)
		}
		if r := req.Messages[1].Reply; r.NoReasoning != c.noReasoning || r.Forget != c.forget {
			t.Errorf("%s: got %+v", name, r)
		}
		if r := req.Messages[3].Reply; r.NoReasoning || r.Forget {
			t.Errorf("%s: a later one is %+v", name, r)
		}
	}
}

func TestTag(t *testing.T) {
	got := Tag("open file", [][2]string{{"path", "/a \"b\"\n<c>&"}, {`bad">`, "x"}}, "x</open_file>y</ OPEN_FILE >z</other>\n")
	want := `<open_file path="/a &quot;b&quot; &lt;c&gt;&amp;" bad_="x">
x< /open_file>y< / OPEN_FILE >z</other>
</open_file>`
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}
