package notes

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/afrase/deshi/internal/log"
)

func TestDue(t *testing.T) {
	first := []log.Body{
		log.Session{}, log.Input{Text: "Serve"},
		log.Command{Call: "c1", Command: "make\n  serve", PID: 42, Out: "out/c1.txt"}, log.Result{Call: "c1", How: log.HowRunning},
	}
	end := log.Ended{Call: "c1", How: log.HowEnded, Exit: new(1), Took: (2*time.Hour + time.Minute).Milliseconds()}
	note := func(how string) []string {
		return []string{`<note kind="command ended" call="c1">make serve, process 42: ` + how + ` Output: "$DESHI_CHAT/out/c1.txt"</note>`}
	}
	told := log.Input{Told: &log.Told{Ended: []string{"c1"}}}
	for name, c := range map[string]struct {
		more  []log.Body
		notes []string
		wakes bool
	}{
		"nothing has ended":    {nil, nil, false},
		"it has ended":         {[]log.Body{end}, note("exit 1 after 2 h 1 min."), true},
		"the user stopped it":  {[]log.Body{log.Ended{Call: "c1", How: log.HowStopped, Took: 3000}}, note("stopped by the user after 3 s."), false},
		"a limit stopped it":   {[]log.Body{log.Ended{Call: "c1", How: log.HowStopped, Reason: "the disk is full"}}, note("stopped after 0 s: the disk is full."), true},
		"a crash cut it off":   {[]log.Body{log.Ended{Call: "c1", How: log.HowUnknown}}, note("cut off when the program that ran it ended."), true},
		"it was told":          {[]log.Body{end, told}, nil, false},
		"it was told and cut":  {[]log.Body{end, told, log.Rewind{To: 5}}, note("exit 1 after 2 h 1 min."), true},
		"its start was cut":    {[]log.Body{end, log.Rewind{To: 2}}, []string{leftOutNote}, false},
		"a summary told it":    {[]log.Body{end, log.Compact{Told: told.Told}}, nil, false},
		"a summary said it is": {[]log.Body{log.Compact{Told: &log.Told{Running: []string{"c1"}}}, end}, note("exit 1 after 2 h 1 min."), true},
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

const (
	leftOutNote = `<note kind="left out">` + leftOutText + `</note>`
	runsNote    = `<note kind="still running">c1: serve, process 42, output "$DESHI_CHAT/out/c1.txt"</note>`
	theirNote   = `<note kind="in another chat" call="c1">serve, process 42, was started in the chat this one was copied from. ` +
		`You get no note when it ends. Leave it alone unless the user asks.</note>`
	folderNote = `<note kind="folder">Your commands now run in /src/shed, no longer in /src/shop.</note>`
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
	endNote := `<note kind="command ended" call="c1">serve, process 42: exit 1 after 0 s. Output: "$DESHI_CHAT/out/c1.txt"</note>`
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
			[]string{`<note kind="folder">Your commands now run in /src/shop, no longer in /src/shed.</note>`}, nil,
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
