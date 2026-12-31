package notes

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/prompts"
)

func TestDue(t *testing.T) {
	first := []log.Body{
		log.Session{}, log.Input{Text: "Serve"},
		log.Command{Call: "c1", Command: "make\n  serve", PID: 42, Out: "out/c1.txt"}, log.Result{Call: "c1", How: log.HowRunning},
	}
	end := log.Ended{Call: "c1", How: log.HowEnded, Exit: new(1), Took: (2*time.Hour + time.Minute).Milliseconds()}
	note := func(attrs string) []string {
		return []string{`<job id="c1" ` + attrs + `>
$DESHI_CHAT/out/c1.txt
</job>`}
	}
	told := log.Input{Told: &log.Told{Ended: []string{"c1"}}}
	for name, c := range map[string]struct {
		more  []log.Body
		notes []string
		wakes bool
	}{
		"nothing has ended":    {nil, nil, false},
		"it has ended":         {[]log.Body{end}, note(`status="failed" exit="1" duration="7260.000s"`), true},
		"the user stopped it":  {[]log.Body{log.Ended{Call: "c1", How: log.HowStopped, Took: 3000}}, note(`status="stopped" duration="3.000s" reason="user"`), false},
		"a limit stopped it":   {[]log.Body{log.Ended{Call: "c1", How: log.HowStopped, Reason: "the disk is full"}}, note(`status="stopped" reason="the disk is full"`), true},
		"a crash cut it off":   {[]log.Body{log.Ended{Call: "c1", How: log.HowUnknown}}, note(`status="unknown" reason="interrupted"`), true},
		"it was told":          {[]log.Body{end, told}, nil, false},
		"it was told and cut":  {[]log.Body{end, told, log.Rewind{To: 5}}, note(`status="failed" exit="1" duration="7260.000s"`), true},
		"its start was cut":    {[]log.Body{end, log.Rewind{To: 2}}, []string{leftOutNote}, false},
		"a summary told it":    {[]log.Body{end, log.Compact{Told: told.Told}}, nil, false},
		"a summary said it is": {[]log.Body{log.Compact{Told: &log.Told{Running: []string{"c1"}}}, end}, note(`status="failed" exit="1" duration="7260.000s"`), true},
	} {
		var records []log.Record
		for _, b := range slices.Concat(first, c.more) {
			records = append(records, log.Record{N: int64(len(records) + 1), Body: b})
		}
		if n := Due(records, false); !reflect.DeepEqual(n.Notes, c.notes) || n.Wakes != c.wakes || (n.Told == nil) != (c.notes == nil) {
			t.Errorf("%s: got %q, %v", name, n.Notes, n.Wakes)
		}
	}
}

var leftOutNote = "<left_out>\n" + prompts.LeftOut() + "\n</left_out>"

const (
	runsNote = `<job id="c1" status="running" pid="42">
$DESHI_CHAT/out/c1.txt
</job>`
	theirNote = `<job id="c1" status="elsewhere" notify="false">
$DESHI_CHAT/out/c1.txt
</job>`
	folderNote = "<cwd>\n/src/shed\n</cwd>"
)

// What a rewind and a fork make due, and for a model that forgets all else.
func TestDueAfterARewindAndInAFork(t *testing.T) {
	shop := log.Session{Folder: "/src/shop"}
	fork := func(at int64, folder string, commands bool) log.Session {
		return log.Session{Folder: folder, First: &log.First{Folder: "/src/shop"}, From: &log.From{At: at, Commands: commands}}
	}
	served := []log.Body{
		log.Input{Text: "Serve"}, log.Command{Call: "c1", Command: "serve", PID: 42, Out: "out/c1.txt"}, log.Result{Call: "c1", How: log.HowRunning}, // 2 to 4
	}
	from := func(first log.Session, more ...log.Body) []log.Body {
		return slices.Concat([]log.Body{first}, served, more)
	}
	end := log.Ended{Call: "c1", How: log.HowEnded, Exit: new(1)}
	endNote := `<job id="c1" status="failed" exit="1">
$DESHI_CHAT/out/c1.txt
</job>`
	both := []string{runsNote, leftOutNote}
	tellBoth := log.Input{Told: &log.Told{Running: []string{"c1"}, LeftOut: true}}
	for name, c := range map[string]struct {
		bodies    []log.Body
		now, anew []string // the notes: for the next message, for a compaction
	}{
		"nothing is new":          {from(shop), nil, []string{runsNote}},
		"its start was cut":       {from(shop, log.Rewind{To: 1}), both, both},
		"that was told":           {from(shop, log.Rewind{To: 1}, tellBoth), nil, []string{runsNote}},
		"and cut too":             {from(shop, log.Rewind{To: 1}, tellBoth, log.Rewind{To: 5}), both, both},
		"and it has ended since":  {from(shop, log.Rewind{To: 1}, tellBoth, end), []string{endNote}, []string{endNote}},
		"the end was cut":         {from(shop, end, log.Input{Told: &log.Told{Ended: []string{"c1"}}}, log.Rewind{To: 4}), []string{endNote}, []string{endNote}},
		"the rewind was undone":   {from(shop, log.Rewind{To: 1}, log.Rewind{To: 4, Undo: true}), nil, []string{runsNote}},
		"no command was cut":      {from(shop, log.Input{Text: "On"}, log.Rewind{To: 4}), nil, []string{runsNote}},
		"what an undo takes back": {[]log.Body{shop, log.Input{}, log.Rewind{To: 1}, served[1], end, log.Rewind{To: 2, Undo: true}}, []string{leftOutNote}, []string{leftOutNote}},
		"a summary that says all": {from(shop, log.Compact{Told: &log.Told{Running: []string{"c1"}}}), nil, []string{runsNote}},
		"a summary was cut":       {from(shop, log.Compact{Told: &log.Told{Running: []string{"c1"}}}, log.Rewind{To: 4}), nil, []string{runsNote}},

		"a fork":                   {from(fork(4, "/src/shop", false)), []string{theirNote}, []string{theirNote}},
		"and it was told":          {from(fork(4, "/src/shop", false), log.Input{Told: &log.Told{Elsewhere: []string{"c1"}}}), nil, nil},
		"its command had ended":    {from(fork(5, "/src/shop", false), end), []string{endNote}, []string{endNote}},
		"more ran in the first":    {from(fork(4, "/src/shop", true)), []string{theirNote, leftOutNote}, []string{theirNote, leftOutNote}},
		"back before all of it":    {from(fork(4, "/src/shop", false), log.Rewind{To: 1}), []string{leftOutNote}, []string{leftOutNote}},
		"another folder":           {[]log.Body{fork(1, "/src/shed", false)}, []string{folderNote}, []string{folderNote}},
		"that was told too":        {[]log.Body{fork(1, "/src/shed", false), log.Input{Told: &log.Told{Folder: "/src/shed"}}}, nil, []string{folderNote}},
		"the summary said nothing": {[]log.Body{fork(1, "/src/shed", false), log.Input{Told: &log.Told{Folder: "/src/shed"}}, log.Compact{}}, []string{folderNote}, []string{folderNote}},
		"and there and back": {
			[]log.Body{fork(2, "/src/shop", false), log.Input{Told: &log.Told{Folder: "/src/shed"}}},
			[]string{"<cwd>\n/src/shop\n</cwd>"}, nil,
		},
	} {
		var records []log.Record
		for _, b := range c.bodies {
			records = append(records, log.Record{N: int64(len(records) + 1), Body: b})
		}
		for anew, want := range map[bool][]string{false: c.now, true: c.anew} {
			n := Due(records, anew)
			if !slices.Equal(n.Notes, want) {
				t.Errorf("%s (%v):\ngot  %q\nwant %q", name, anew, n.Notes, want)
			}
			if n.Told == nil {
				continue
			}
			// What was told once isn't due again.
			after := append(slices.Clip(records), log.Record{N: int64(len(records) + 1), Body: log.Input{Told: n.Told}})
			if again := Due(after, false); !anew && again.Told != nil {
				t.Errorf("%s: told again is %q", name, again.Notes)
			}
			after[len(records)].Body = log.Compact{Told: n.Told}
			if again := Due(after, false); anew && again.Told != nil {
				t.Errorf("%s: after a compaction these are due: %q", name, again.Notes)
			}
		}
	}
}

// What the model knows of the tool servers is what it was told last, on this
// path and since the last compaction.
func TestKnownServers(t *testing.T) {
	oven, mill := &log.Server{Entry: "a1", Tools: "b1"}, &log.Server{Entry: "a2", Tools: "b2"}
	tell := func(servers map[string]*log.Server) log.Input { return log.Input{Told: &log.Told{Servers: servers}} }
	both := tell(map[string]*log.Server{"oven": oven, "mill": mill})
	less := tell(map[string]*log.Server{"oven": nil, "mill": {Entry: "a2", Tools: "b3"}})
	for name, c := range map[string]struct {
		bodies []log.Body
		want   map[string]log.Server
	}{
		"nothing":               {[]log.Body{log.Input{Text: "Bake"}}, map[string]log.Server{}},
		"two":                   {[]log.Body{both, log.Input{Text: "Bake"}}, map[string]log.Server{"oven": *oven, "mill": *mill}},
		"one gone, one changed": {[]log.Body{both, less}, map[string]log.Server{"mill": {Entry: "a2", Tools: "b3"}}},
		"that was cut":          {[]log.Body{both, less, log.Rewind{To: 2}}, map[string]log.Server{"oven": *oven, "mill": *mill}},
		"a compaction": {
			[]log.Body{both, log.Compact{Told: &log.Told{Servers: map[string]*log.Server{"oven": oven}}}}, map[string]log.Server{"oven": *oven},
		},
	} {
		records := []log.Record{{N: 1, Body: log.Session{}}}
		for _, b := range c.bodies {
			records = append(records, log.Record{N: int64(len(records) + 1), Body: b})
		}
		if got := KnownOn(records).Servers; !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v", name, got)
		}
	}
}

func TestJobTimesAndOrder(t *testing.T) {
	at := time.Date(2026, 12, 30, 11, 6, 12, 347000000, time.FixedZone("shop", 3600))
	first := log.Command{Call: "c1", PID: 12, Out: "out/c1.txt"}
	second := log.Command{Call: "c2", PID: 34, Out: "out/c2.txt"}
	var rs []log.Record
	for i, body := range []log.Body{
		log.Session{}, first, log.Result{How: log.HowRunning, Call: "c1"}, second, log.Result{How: log.HowRunning, Call: "c2"},
		log.Ended{Call: "c2", How: log.HowStopped, At: at.Add(-time.Millisecond), Took: 31, Reason: "limit \"x\"\n<a>&"},
		log.Ended{Call: "c1", How: log.HowEnded, At: at, Took: 5023, Exit: new(0)},
	} {
		rs = append(rs, log.Record{N: int64(i + 1), Time: at.Add(time.Hour).UTC(), Body: body})
	}
	n := Due(rs, false)
	want := []string{`<job id="c2" status="stopped" time="11:06:12.346" duration="0.031s" reason="limit &quot;x&quot; &lt;a&gt;&amp;">
$DESHI_CHAT/out/c2.txt
</job>`, `<job id="c1" status="completed" exit="0" time="11:06:12.347" duration="5.023s">
$DESHI_CHAT/out/c1.txt
</job>`}
	if !slices.Equal(n.Notes, want) || !n.Wakes || !slices.Equal(n.Told.Ended, []string{"c2", "c1"}) {
		t.Fatalf("out of order or wrong end times: %+v", n)
	}
}
