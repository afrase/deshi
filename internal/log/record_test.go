package log

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

var noon = time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

// samples has a record of each kind with all its fields set, and the exact
// line it is on disk. A change here is a change of the format.
var samples = []struct {
	body Body
	line string
}{
	{
		Session{
			V: 1, ID: "b", Folder: "/src/bakery-2",
			From: &From{ID: "a", At: 88, Commands: true}, First: &First{ID: "a", Folder: "/src/bakery"},
			System: "You bake <bread>.", Tool: Tool{Name: "bash", Description: "Runs it.", Schema: json.RawMessage(`{"type":"object"}`)},
		},
		`"k":"session","v":1,"id":"b","folder":"/src/bakery-2","from":{"id":"a","at":88,"commands":true},` +
			`"first":{"id":"a","folder":"/src/bakery"},"system":"You bake <bread>.",` +
			`"tool":{"name":"bash","description":"Runs it.","input_schema":{"type":"object"}}}`,
	},
	{
		Session{V: 2, ID: "c", Folder: "/src", System: "You bake.", Tools: []Tool{{Name: "bash"}, {Name: "mcp", Schema: json.RawMessage(`{"type":"object"}`)}}},
		`"k":"session","v":2,"id":"c","folder":"/src","system":"You bake.",` +
			`"tools":[{"name":"bash"},{"name":"mcp","input_schema":{"type":"object"}}]}`,
	},
	{
		Session{V: 4, ID: "d", Folder: "/src", System: "You bake.", Environment: "system: Linux (arm64)\nstarted: 2026-12-24"},
		`"k":"session","v":4,"id":"d","folder":"/src","system":"You bake.","environment":"system: Linux (arm64)\nstarted: 2026-12-24"}`,
	},
	{
		Session{
			V: 5, ID: "e", Folder: "/shop", From: &From{ID: "d", At: 6}, First: &First{ID: "d", Folder: "/src", V: 4},
			System: "You bake.", Environment: "system: Linux (arm64)\nstarted: 2026-12-24",
		},
		`"k":"session","v":5,"id":"e","folder":"/shop","from":{"id":"d","at":6},` +
			`"first":{"id":"d","folder":"/src","v":4},"system":"You bake.","environment":"system: Linux (arm64)\nstarted: 2026-12-24"}`,
	},
	{
		Options{
			Connection: "work", API: "messages", URL: "https://api.example", Model: "baker-1", Effort: "high",
			Window: 200000, Output: 64000, Adaptive: true, Unsure: true, Efforts: []string{"low", "high"}, Refused: "max",
		},
		`"k":"options","connection":"work","api":"messages","url":"https://api.example","model":"baker-1",` +
			`"effort":"high","window":200000,"output":64000,"adaptive":true,"unsure":true,"efforts":["low","high"],"refused":"max"}`,
	},
	{
		Options{Connection: "work", API: "messages", URL: "https://api.example", Model: "loaf", Effort: "high", Choices: []string{"low", "high"}},
		`"k":"options","connection":"work","api":"messages","url":"https://api.example","model":"loaf","effort":"high","choices":["low","high"]}`,
	},
	{ // that there are no efforts is an answer too
		Options{Connection: "work", API: "messages", URL: "https://api.example", Model: "baker-0", Efforts: []string{}},
		`"k":"options","connection":"work","api":"messages","url":"https://api.example","model":"baker-0","efforts":[]}`,
	},
	{ // and so is silence; older versions wrote this line for both
		Options{Connection: "work", API: "messages", URL: "https://api.example", Model: "loaf"},
		`"k":"options","connection":"work","api":"messages","url":"https://api.example","model":"loaf"}`,
	},
	{Turn{Turn: 2, Cause: "command ended", Program: "shop"}, `"k":"turn","turn":2,"cause":"command ended","program":"shop"}`},
	{
		Input{
			ID: "p1", Steered: true, Notes: []string{`<note kind="continue">Go on.</note>`},
			Told: &Told{Running: []string{"c1"}, Ended: []string{"c2"}, Elsewhere: []string{"c3"}, Folder: "/src", LeftOut: true},
			Text: "Is the bread done & sliced?", Files: []File{{Path: "/src/AGENTS.md", Text: "Use rye."}},
			Images: []Image{{File: "img/ab.png", Type: "image/png", Bytes: 9}},
		},
		`"k":"input","id":"p1","steered":true,"notes":["<note kind=\"continue\">Go on.</note>"],` +
			`"told":{"running":["c1"],"ended":["c2"],"elsewhere":["c3"],"folder":"/src","left_out":true},` +
			`"text":"Is the bread done & sliced?","files":[{"path":"/src/AGENTS.md","text":"Use rye."}],` +
			`"images":[{"file":"img/ab.png","type":"image/png","bytes":9}]}`,
	},
	{ // not reached yet, known, the host's own, and gone
		Input{Told: &Told{Servers: map[string]*Server{"shed": {Entry: "2f"}, "oven": {Entry: "1c", Tools: "9f"}, "home": {Tools: "77"}, "barn": nil}}},
		`"k":"input","told":{"servers":{"barn":null,"home":{"tools":"77"},"oven":{"entry":"1c","tools":"9f"},"shed":{"entry":"2f"}}}}`,
	},
	{Request{Bytes: 2140, For: ForTurn}, `"k":"request","bytes":2140,"for":"turn"}`},
	{
		Void{
			Request: 5, Again: noon, Usage: &Usage{Input: 3},
			Error: Error{Kind: "overloaded", Status: 529, Code: "busy", Param: "input", Message: "Busy", RequestID: "r1", RetryAfter: 1500},
		},
		`"k":"void","request":5,"error":{"kind":"overloaded","status":529,"code":"busy","param":"input","message":"Busy","request_id":"r1",` +
			`"retry_after_ms":1500},"usage":{"input":3,"cache_read":0,"cache_write":0,"output":0},"again":"2026-12-24T12:00:00Z"}`,
	},
	{
		Reply{
			Request: 7, By: By{"messages", "https://api.example", "baker-1"}, Stop: StopToolUse, Cut: true, Text: "I'll look.",
			Thinking: "Hm.", Calls: []Call{{Call: "c1", ID: "toolu_01", Command: "ls", Wait: 5, Bad: "{"}}, Half: true,
			Raw:   json.RawMessage(`[{"type":"text","text":"I'll look."}]`),
			Usage: &Usage{Input: 1, CacheRead: 2, CacheWrite: 3, Output: 4, Thinking: 5, Cost: 0.25},
		},
		`"k":"reply","request":7,"by":["messages","https://api.example","baker-1"],"stop":"tool_use","cut":true,` +
			`"text":"I'll look.","thinking":"Hm.","calls":[{"call":"c1","id":"toolu_01","command":"ls","wait":5,"bad":"{"}],"half":true,` +
			`"raw":[{"type":"text","text":"I'll look."}],` +
			`"usage":{"input":1,"cache_read":2,"cache_write":3,"output":4,"thinking":5,"cost":0.25}}`,
	},
	{
		Reply{Stop: StopToolUse, Calls: []Call{{Call: "c2", ID: "t2", Tool: "mcp", Input: json.RawMessage(`{"server":"oven","a":[1.0,"<b>"]}`)}, {Call: "c3", ID: "t3", Tool: "mcp", Bad: "["}}},
		`"k":"reply","request":0,"by":["","",""],"stop":"tool_use","text":"","calls":[` +
			`{"call":"c2","id":"t2","command":"","tool":"mcp","input":{"server":"oven","a":[1.0,"<b>"]}},` +
			`{"call":"c3","id":"t3","command":"","tool":"mcp","bad":"["}]}`,
	},
	{
		Command{Call: "c1", Command: "ls", PID: 4242, Start: noon.Add(118 * time.Millisecond), Out: "out/c1.txt"},
		`"k":"command","call":"c1","command":"ls","pid":4242,"start":"2026-12-24T12:00:00.118Z","out":"out/c1.txt"}`,
	},
	{
		Command{Call: "c2", Server: "oven", Tool: "bake", Start: noon, Out: "out/c2.txt"},
		`"k":"command","call":"c2","server":"oven","tool":"bake","pid":0,"start":"2026-12-24T12:00:00Z","out":"out/c2.txt"}`,
	},
	{
		Result{Call: "c1", How: HowEnded, Exit: new(0), Took: 3200, Bytes: 812, Left: true, Text: "rye\n[exit 0, 3.2 s]"},
		`"k":"result","call":"c1","how":"ended","exit":0,"ms":3200,"bytes":812,"left":true,"text":"rye\n[exit 0, 3.2 s]"}`,
	},
	{
		Result{Call: "c2", How: HowEnded, Text: "[done]", Failed: true, Images: []Image{{File: "img/ab.png", Type: "image/png", Bytes: 9}}, Asks: true, Out: "out/c2.txt"},
		`"k":"result","call":"c2","how":"ended","text":"[done]","failed":true,` +
			`"images":[{"file":"img/ab.png","type":"image/png","bytes":9}],"asks":true,"out":"out/c2.txt"}`,
	},
	{
		Result{Call: "c4", How: HowEnded, Text: "rye\n[done]", Written: [][2]int{{0, 4}}, Named: []string{"img/cd"}, Missed: []Missed{{Why: "it is broken"}, {File: true}}},
		`"k":"result","call":"c4","how":"ended","text":"rye\n[done]","written":[[0,4]],"named":["img/cd"],"missed":[{"why":"it is broken"},{"file":true}]}`,
	},
	{
		Result{Call: "c3", How: HowRunning, JobBytes: 60, Text: "<job id=\"c3\" status=\"running\">\n$DESHI_CHAT/out/c3.txt\n</job>"},
		`"k":"result","call":"c3","how":"running","text":"<job id=\"c3\" status=\"running\">\n$DESHI_CHAT/out/c3.txt\n</job>","job_bytes":60}`,
	},
	{
		Ended{At: noon, Call: "c3", How: HowEnded, Exit: new(0), Took: 5023},
		`"k":"ended","at":"2026-12-24T12:00:00Z","call":"c3","how":"ended","exit":0,"ms":5023}`,
	},
	{Ended{Call: "c1", How: HowStopped, Exit: new(143), Took: 9}, `"k":"ended","call":"c1","how":"stopped","exit":143,"ms":9}`},
	{
		Shrink{Why: "413", Drop: []Drop{{N: 4, Image: new(0), Text: "[image]"}, {N: 9, Text: "[output]"}}, Before: 10, After: 5},
		`"k":"shrink","why":"413","drop":[{"n":4,"image":0,"text":"[image]"},{"n":9,"text":"[output]"}],"before":10,"after":5}`,
	},
	{
		Shrink{Why: "400", New: true, Drop: []Drop{{N: 9, Image: new(0), Text: "[image]"}}, Before: 10, After: 5},
		`"k":"shrink","why":"400","new":true,"drop":[{"n":9,"image":0,"text":"[image]"}],"before":10,"after":5}`,
	},
	{
		Compact{
			Request: 12, By: CompactByUser, How: CompactModel, Told: &Told{Folder: "/src"}, Text: "So far.", Whole: "So far, so good.",
			More:   []string{"c1 ended"},
			Files:  []File{{Path: "/src/AGENTS.md", Text: "Use rye."}},
			Images: []Image{{File: "img/ab.png", Type: "image/png", Bytes: 9}},
			Before: 90, After: 9, Usage: &Usage{Output: 1},
		},
		`"k":"compact","request":12,"by":"user","how":"model","told":{"folder":"/src"},"text":"So far.","whole":"So far, so good.","more":["c1 ended"],` +
			`"files":[{"path":"/src/AGENTS.md","text":"Use rye."}],` +
			`"images":[{"file":"img/ab.png","type":"image/png","bytes":9}],"before":90,"after":9,` +
			`"usage":{"input":0,"cache_read":0,"cache_write":0,"output":1}}`,
	},
	{Rewind{To: 1, Undo: true}, `"k":"rewind","to":1,"undo":true}`},
	{
		End{Turn: 2, How: EndFailed, Error: &Error{Kind: "refused", Status: 400}},
		`"k":"end","turn":2,"how":"failed","error":{"kind":"refused","status":400}}`,
	},
}

func TestEachKindHasItsLine(t *testing.T) {
	seen := map[string]bool{}
	for i, s := range samples {
		n := int64(i + 1)
		if _, first := s.body.(Session); first {
			n = 1
		}
		line, err := encode(Record{N: n, Time: noon, Body: s.body})
		if err != nil {
			t.Fatal(err)
		}
		want := `{"n":` + string(mustJSON(t, n)) + `,"t":"2026-12-24T12:00:00Z",` + s.line + "\n"
		if string(line) != want {
			t.Errorf("%s\n got %s\nwant %s", s.body.kind(), line, want)
		}
		r, err := decode(line, n)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(r, Record{N: n, Time: noon, Body: s.body}) {
			t.Errorf("%s came back as %+v", s.body.kind(), r)
		}
		seen[s.body.kind()] = true
	}
	if len(seen) != len(bodies) {
		t.Errorf("%d kinds have a sample, of %d", len(seen), len(bodies))
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRawJSONKeepsItsBytes(t *testing.T) {
	for _, raw := range []string{
		`[{"z":1,"a":{"b":[]},"z":2}]`,              // order, and a key twice
		`{"html":"<b>&</b>","esc":"\u003cb\u003e"}`, // neither form becomes the other
		`{"slash":"a\/b","e":"é \u00e9 😀 \ud83d\ude00"}`,
		`[1.0,1E5,-0,12345678901234567890123]`,
		`{"thinking":"","signature":"EqQB+/="}`,
		`"\ud800"`, // half a pair
	} {
		if got := rawTwice(t, raw); got != raw {
			t.Errorf("%s came back as %s", raw, got)
		}
	}
	if got := rawTwice(t, " [ {\"a\" : \"x  y\"},\n\t2 ] "); got != `[{"a":"x  y"},2]` {
		t.Errorf("only the space between tokens may go, got %s", got)
	}
	rawTwice(t, "\"a\u2028b\"")
}

// rawTwice writes and reads a reply with raw, twice, and checks that the
// second time changes nothing.
func rawTwice(t *testing.T, raw string) string {
	t.Helper()
	back := json.RawMessage(raw)
	var first string
	for i := range 2 {
		line, err := encode(Record{N: 2, Body: Reply{Raw: back}})
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Count(line, []byte("\n")) != 1 {
			t.Fatalf("not one line: %q", line)
		}
		r, err := decode(line, 2)
		if err != nil {
			t.Fatal(err)
		}
		back = r.Body.(Reply).Raw
		if i == 0 {
			first = string(back)
		}
	}
	if string(back) != first {
		t.Errorf("written again, %s became %s", first, back)
	}
	return first
}

func TestBrokenRawIsNotWritten(t *testing.T) {
	l, _, err := Create(t.TempDir(), Session{})
	if err != nil {
		t.Fatal(err)
	}
	defer closeLog(t, l)
	if _, err := l.Append(Reply{Raw: json.RawMessage(`[{"type":`)}); err == nil {
		t.Error("half a JSON value was taken")
	}
	if r, err := l.Append(End{}); err != nil || r.N != 2 {
		t.Errorf("the next record: %+v, %v", r, err)
	}
}

func TestDecodeRefuses(t *testing.T) {
	for what, line := range map[string]string{
		"another number":       `{"n":3,"k":"end"}`,
		"a second session":     `{"n":2,"k":"session"}`,
		"a rewind to itself":   `{"n":2,"k":"rewind","to":2}`,
		"a rewind to nowhere":  `{"n":2,"k":"rewind"}`,
		"a field of no use":    `{"n":2,"k":"end","turn":"two"}`,
		"half a line":          `{"n":2,"k":"end"`,
		"an empty line":        ``,
		"what a crash can put": strings.Repeat("\x00", 20),
	} {
		if r, err := decode([]byte(line), 2); err == nil {
			t.Errorf("%s was read as %+v", what, r)
		}
	}
	if _, err := decode([]byte(`{"n":1,"k":"end"}`), 1); err == nil {
		t.Error("a chat began without its session record")
	}
}
