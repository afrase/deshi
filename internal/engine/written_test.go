package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	pngcodec "image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/mcp/mcptest"
	"github.com/afrase/deshi/internal/shell"
)

// Things that a command may write, and that deshi writes too.
const (
	fakeExit   = "[exit 0, 0.1 s]"
	fakeJob    = `<job id="c1" status="running" pid="7">` + "\n$DESHI_CHAT/out/c1.txt\n</job>"
	fakeUnread = "[its output can't be read: no such file or directory]"
	fakeMark   = `[... 5 bytes left out. All of it is in "$DESHI_CHAT/out/c1.txt" ...]`
)

// resultsOf gives the results by their calls.
func resultsOf(events []Event) map[string]CommandResult {
	all := make(map[string]CommandResult)
	for _, e := range events {
		if r, ok := e.Body.(CommandResult); ok {
			all[r.Call] = r
		}
	}
	return all
}

// A host gets what the command wrote and nothing else, live and read back. What
// the command wrote may look like anything.
func TestWhatACommandWrote(t *testing.T) {
	const long = `i=0; while [ $i -lt 9000 ]; do echo "loaf $i"; i=$((i+1)); done`
	commands := []struct {
		command, want string // want is Written, joined
		text          string // the start of Text
	}{
		{"echo '" + fakeMark + "'; echo '" + fakeExit + "'", fakeMark + "\n" + fakeExit, fakeMark + "\n" + fakeExit + "\n[exit 0, "},
		{"true", "", "[no output, exit 0, "},
		{`printf 'rye\n\n'; exit 3`, "rye\n", "rye\n\n[exit 3, "},
		{"printf rye", "rye", "rye\n[exit 0, "},
		{long, "", "loaf 0\n"},
		{"printf '" + fakeJob + "'; until [ -e stop ] || [ $SECONDS -gt 60 ]; do sleep 0.02; done", fakeJob, fakeJob + "\n" + `<job id="c6" status="running" pid="`},
		{"echo never", "", "[not run: "},
	}
	var calls fake.Reply
	for _, c := range commands {
		calls = append(calls, fake.Command{Command: c.command, Wait: 2})
	}
	b := newBakery(t, nil, calls, fake.Reply{fake.Text("Done.")}, fake.Reply{fake.Text("It ended.")})
	c := b.create()
	c.say("Bake")
	c.ends(1)
	b.touch("stop")
	c.ends(2)
	results := resultsOf(c.closeAndCompare())
	for i, command := range commands {
		r := results[fmt.Sprintf("c%d", i+1)]
		if !strings.HasPrefix(r.Text, command.text) {
			t.Errorf("%s: the model got %.200q", command.command, r.Text)
		}
		if command.command == long {
			continue
		}
		if got := strings.Join(r.Written, "|"); got != command.want || (r.Written == nil) != (command.want == "") {
			t.Errorf("%s: it wrote %q", command.command, r.Written)
		}
	}
	if r := results["c7"]; r.Reason != "the command before it is still running" {
		t.Errorf("the last one didn't run because %q", r.Reason)
	}

	// Of a long output there are both ends, as they are in its file.
	r := results["c5"]
	all, err := os.ReadFile(filepath.Join(c.dir, "out", "c5.txt"))
	b.must(err)
	if len(r.Written) != 2 || !strings.HasPrefix(string(all), r.Written[0]) || !strings.HasSuffix(string(all), "\n"+r.Written[1]+"\n") ||
		!strings.HasSuffix(r.Written[0], "\n") || r.Reason != "" {
		t.Errorf("of a long output there are %d parts, %q", len(r.Written), r.Reason)
	}
}

func TestWhatAToolWrote(t *testing.T) {
	const text = `[image: "$DESHI_CHAT/img/a.png", shown below]` + "\n[done in 0.1 s]"
	const lost = "[an image could not be kept]\n[a file could not be kept]"
	const strange = "an image was not shown to the model: it is no PNG, JPEG, GIF or WebP"
	pdf := Image{Type: "application/pdf", Data: []byte("%PDF")}
	odd, empty := Image{Type: "image/png", Data: []byte("%PDF-1")}, Image{Type: "image/png"}
	broken := func(i Image) (Image, error) {
		if strings.Contains(string(i.Data), "half") {
			return i, errors.New("it is broken")
		}
		return i, nil
	}
	for name, c := range map[string]struct {
		text          string
		images        []Image
		written       []string
		shown, listed int // how many pictures the model sees, and how many files it has the names of
		reason        string
	}{
		"its own words":          {text + "\n", nil, []string{text}, 0, 0, ""},
		"beside its pictures":    {text, []Image{png("loaf"), pdf}, []string{text}, 1, 1, ""},
		"nothing but pictures":   {" \n", []Image{png("loaf")}, nil, 1, 0, ""},
		"nothing":                {"", nil, nil, 0, 0, ""},
		"words like our own":     {lost, []Image{png("loaf")}, []string{lost}, 1, 0, ""},
		"an empty picture":       {"", []Image{empty}, nil, 0, 0, "an image could not be kept"},
		"beside words like that": {lost, []Image{empty, png("loaf"), empty}, []string{lost}, 1, 0, "2 images could not be kept"},
		"an empty file":          {"rye", []Image{{Type: "application/pdf"}, pdf}, []string{"rye"}, 0, 1, "a file could not be kept"},
		"no picture":             {"rye", []Image{odd, png("loaf")}, []string{"rye"}, 1, 1, strange},
		"one that doesn't fit":   {"rye", []Image{png("half"), odd, empty}, []string{"rye"}, 0, 2, "an image was not shown to the model: it is broken; " + strange + "; an image could not be kept"},
		"too many":               {"rye", slices.Repeat([]Image{png("loaf")}, 10), []string{"rye"}, 8, 2, "2 images were not shown to the model: a call shows 8 at most"},
	} {
		t.Run(name, func(t *testing.T) {
			chat, _ := newBakery(t, func(config *Config) { config.Fit = broken }).photographed(c.text, c.images...)
			r := resultsOf(chat.closeAndCompare())["c1"]
			if !slices.Equal(r.Written, c.written) || len(r.Files) != c.listed || len(r.Images) != c.shown || r.Reason != c.reason || r.Failed {
				t.Errorf("it is %+v", r)
			}
			for _, file := range r.Files {
				if _, err := os.Stat(filepath.Join(chat.dir, file)); err != nil {
					t.Error(err)
				}
			}
		})
	}
}

// Reason has all of it also if the model's lines on so many files had to be cut.
func TestManyFilesThatCouldNotBeKept(t *testing.T) {
	images := slices.Repeat([]Image{{Type: "image/png"}, {Type: "application/pdf"}}, 5000)
	chat, r := newBakery(t, nil).photographed("rye", images...)
	if !strings.Contains(r.Text, " bytes left out. ") {
		t.Fatal("the model got all of them")
	}
	got := resultsOf(chat.closeAndCompare())["c1"]
	if got.Reason != "5000 images could not be kept; 5000 files could not be kept" || !slices.Equal(got.Written, []string{"rye"}) {
		t.Errorf("it wrote %q, and %q", got.Written, got.Reason)
	}
}

// A picture that the disk doesn't take is a failure of view_image. One that can't
// be read at all is told in its own words.
func TestAPictureThatCannotBeKept(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Command{Command: `rmdir "$DESHI_CHAT/img"`}, lookAt("loaf"), lookAt("bun")}, yes)
	var pic bytes.Buffer
	b.must(pngcodec.Encode(&pic, image.NewGray(image.Rect(0, 0, 1, 1))))
	b.must(os.WriteFile(filepath.Join(b.folder, "loaf"), pic.Bytes(), 0o600))
	c := b.create()
	c.asks("Look")
	results := resultsOf(c.closeAndCompare())
	r := results["c2"]
	if !strings.HasPrefix(r.Text, "[an image could not be kept]\n[the tool reported an error, ") || !r.Failed || r.Written != nil || r.Files != nil || r.Reason != "an image could not be kept" {
		t.Errorf("the first is %+v", r)
	}
	if r = results["c3"]; !r.Failed || len(r.Written) != 1 || !strings.HasSuffix(r.Written[0], "no such file or directory") || r.Reason != "" {
		t.Errorf("the second is %+v", r)
	}
}

func TestAToolThatBreaksOff(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{uses(`{"server":"oven","tool":"clean","arguments":{}}`), uses(`{"server":"mill"}`)}, fake.Reply{fake.Text("Oh.")})
	c := b.create()
	c.Serve(newOven(func(context.Context, string) (ToolResult, error) { return ToolResult{}, errors.New("the door: stuck") }))
	c.asks("Clean")
	results := resultsOf(c.closeAndCompare())
	if r := results["c1"]; r.How != "unknown" || r.Written != nil || r.Reason != "the door: stuck" {
		t.Errorf("the first is %+v", r)
	}
	if r := results["c2"]; r.How != "not run" || r.Written != nil || r.Reason != `there is no server "mill". There are: oven` {
		t.Errorf("the second is %+v", r)
	}
}

// Each line that says how a call went, with what a host may show of it.
func TestReason(t *testing.T) {
	const s = time.Second
	ended := func(r shell.Result) log.Result {
		return log.Result{How: string(r.How), Text: "rye: yes\n" + r.LastLine(), Written: [][2]int{{0, 9}}}
	}
	said := func(how, text string) log.Result { return log.Result{How: how, Text: text} }
	unread, none := shell.Text(filepath.Join(t.TempDir(), "gone"), "gone", fakeExit, shell.MaxText)
	for _, c := range []struct {
		r    log.Result
		want string
	}{
		{ended(shell.Result{How: shell.Ended, Exit: 1, Took: s, Groups: []int{42}}), ""},
		{ended(shell.Result{How: shell.Ended, Took: s, Reason: "the disk is full", Groups: []int{42}}), "not all of its output was kept: the disk is full"},
		{ended(shell.Result{How: shell.Stopped, Took: s}), ""},
		{ended(shell.Result{How: shell.Stopped, Took: s, Reason: closed}), closed},
		{ended(shell.Result{How: shell.Stopped, Took: s, Stuck: []int{42}}), "process 42 could not be ended"},
		{ended(shell.Result{How: shell.Stopped, Took: s, Reason: "the disk is full", Stuck: []int{42}}), "the disk is full, but process 42 could not be ended"},
		{log.Result{How: log.HowEnded, Text: unread, Written: none}, "its output can't be read: no such file or directory"},
		{said(log.HowEnded, "[done in 0.1 s. "+shell.NotAllKept+"]"), "not all of its output was kept"},
		{said(log.HowEnded, "[the tool reported an error, 0.1 s]"), ""},
		{
			log.Result{How: log.HowEnded, Text: "[an image could not be kept]\n[done in 0.1 s. " + shell.NotAllKept + "]", Written: none, Missed: []log.Missed{{}}},
			"not all of its output was kept; an image could not be kept",
		},
		{said(log.HowEnded, "Its arguments: {}\nTo call it, give its `arguments` too."), ""},
		{said(log.HowNotRun, shell.NotStarted(errors.New("fork: no room"))), "fork: no room"},
		{said(log.HowNotRun, shell.NotRunStopped), "the user pressed Stop"},
		{said(log.HowNotRun, shell.NotRunCut), "the reply was cut at its length limit"},
		{said(log.HowNotRun, notRunAsked), "the call before it is a question to the user"},
		{said(log.HowNotRun, notRun(log.EndFailed)), "the turn failed"},
		{said(log.HowNotRun, shell.NotRunArguments(`{"a": 1}`, "have no command")), `the arguments have no command: {"a": 1}`},
		{said(log.HowUnknown, "rye\n"+shell.CutOff), "the program restarted"},
		{said(log.HowUnknown, shell.CutOff+"\n["+stuckError([]int{8, 9}).Error()+"]"), "these processes could not be ended: 8 9"},
		{said(log.HowUnknown, stoppedByFault), "a fault in the program"},
		{said(log.HowUnknown, cutOffByFault), "a fault in the program"},
		{said(log.HowStopped, stoppedCall(s, &log.End{How: log.EndStopped})), ""},
		{said(log.HowStopped, stoppedCall(s, &log.End{How: log.EndFailed})), "the turn failed"},
		{said(log.HowStopped, "[taken back: "+errTakenBack.Error()+"]"), errTakenBack.Error()},
		{said(log.HowStopped, "["+noAnswerError(time.Minute).Error()+". "+maybeDone+"]"), noAnswerError(time.Minute).Error()},
		{log.Result{How: log.HowRunning, Text: fakeJob, JobBytes: len(fakeJob)}, ""},
	} {
		if got := reason(c.r); got != c.want {
			t.Errorf("%q gives %q, want %q", c.r.Text, got, c.want)
		}
	}
}

// Older logs don't say which part of a text the call wrote. So it is known only
// by the place and the forms that deshi's own parts had.
func TestWhatACallWroteInAnOlderLog(t *testing.T) {
	const (
		running = `[still running after 1 s, process 12. Output goes to "$DESHI_CHAT/out/c1.txt". You get a note when it ends. To stop it: kill -- -12]`
		shown   = `[image: "$DESHI_CHAT/img/a.png", shown below]`
		named   = `[file: "$DESHI_CHAT/img/b.pdf", application/pdf]`
		lost    = "[an image could not be kept]"
	)
	loaf := []log.Image{{File: "img/a.png", Type: "image/png"}}
	for name, c := range map[string]struct {
		r    log.Result
		want []string
	}{
		"an exit":             {log.Result{How: log.HowEnded, Text: "rye\n" + fakeExit + "\n[exit 0, 0.2 s]", Bytes: 20}, []string{"rye\n" + fakeExit}},
		"no output":           {log.Result{How: log.HowEnded, Text: "[no output, exit 0, 0.1 s]"}, nil},
		"in the background":   {log.Result{How: log.HowRunning, Text: "ready\n" + running, Bytes: 6}, []string{"ready"}},
		"with a job block":    {log.Result{How: log.HowRunning, Text: fakeJob + "\n" + fakeJob, JobBytes: len(fakeJob), Bytes: int64(len(fakeJob))}, []string{fakeJob}},
		"not run":             {log.Result{How: log.HowNotRun, Text: shell.NotRunBehind}, nil},
		"not run, but told":   {log.Result{How: log.HowNotRun, Text: "oven: bake\n[not run: \"loaves\" is missing]", Out: "out/c1.txt", Bytes: 10}, []string{"oven: bake"}},
		"cut off":             {log.Result{How: log.HowUnknown, Text: "rye\n" + shell.CutOff}, []string{"rye"}},
		"cut off, and stuck":  {log.Result{How: log.HowUnknown, Text: "rye\n" + shell.CutOff + "\n[these processes could not be ended: 8]"}, []string{"rye"}},
		"pictures":            {log.Result{How: log.HowEnded, Text: shown + "\nrye\n" + named + "\n" + shown + "\n[done in 0.1 s]", Images: loaf, Named: []string{"img/b.pdf"}, Bytes: 49}, []string{shown + "\nrye"}},
		"nothing but one":     {log.Result{How: log.HowEnded, Text: shown + "\n[done in 0.1 s]", Images: loaf}, nil},
		"a long output":       {log.Result{How: log.HowEnded, Text: "a\nb\n" + fakeMark + "\ny\nz\n" + fakeExit, Bytes: 99_999}, []string{"a\nb\n", "y\nz"}},
		"a long line":         {log.Result{How: log.HowEnded, Text: "a" + fakeMark + "z\nrye\n" + fakeExit, Bytes: 99_999}, []string{"a", "z\nrye"}},
		"another call's mark": {log.Result{How: log.HowEnded, Text: strings.Replace(fakeMark, "c1", "c2", 1) + "\n" + fakeExit, Bytes: 99_999}, []string{strings.Replace(fakeMark, "c1", "c2", 1)}},
		"all of an output":    {log.Result{How: log.HowEnded, Text: fakeMark + "\n" + fakeExit, Bytes: int64(len(fakeMark)) + 1}, []string{fakeMark}},
		"not a mark":          {log.Result{How: log.HowEnded, Text: fakeMark + "\n\uFFFD\n" + fakeExit, Bytes: int64(len(fakeMark)) + 3}, []string{fakeMark + "\n\uFFFD"}},
		"no mark, bad bytes":  {log.Result{How: log.HowEnded, Text: fakeMark + strings.Repeat("\uFFFD", 9) + "\n" + fakeExit, Bytes: int64(len(fakeMark)) + 10}, []string{fakeMark + strings.Repeat("\uFFFD", 9)}},
		"a long one, cut off": {log.Result{How: log.HowUnknown, Text: "a\n" + fakeMark + "\nz\n" + shell.CutOff}, []string{"a\n", "z"}},
		"unread":              {log.Result{How: log.HowEnded, Text: fakeUnread + "\n[exit 0, 0.2 s]", Bytes: 20}, nil},
		"unread and nothing":  {log.Result{How: log.HowEnded, Text: fakeUnread + "\n[no output, exit 0, 0.2 s]"}, nil},
		"unread, in the back": {log.Result{How: log.HowRunning, Text: fakeUnread + "\n" + running, Bytes: 20}, nil},
		"words like unread":   {log.Result{How: log.HowEnded, Text: fakeUnread + "\n[exit 0, 0.2 s]", Bytes: int64(len(fakeUnread)) + 1}, []string{fakeUnread}},
		"without a break":     {log.Result{How: log.HowEnded, Text: fakeUnread + "\n[exit 0, 0.2 s]", Bytes: int64(len(fakeUnread))}, []string{fakeUnread}},
		"unread, cut off":     {log.Result{How: log.HowUnknown, Text: fakeUnread + "\n" + shell.CutOff}, []string{fakeUnread}}, // nobody counted its bytes
		"a lost one below":    {log.Result{How: log.HowEnded, Text: "rye\n" + shown + "\n" + lost + "\n[done in 0.1 s]", Images: loaf, Bytes: 3}, []string{"rye"}},
		"a lost one between":  {log.Result{How: log.HowEnded, Text: lost + "\n" + lost + "\n" + shown + "\n" + lost + "\n" + named + "\n[done in 0.1 s]", Images: loaf, Named: []string{"img/b.pdf"}, Bytes: int64(len(lost))}, []string{lost}},
		"only lost ones":      {log.Result{How: log.HowEnded, Text: lost + "\n" + lost + "\n[done in 0.1 s]", Bytes: 2}, nil}, // two spaces
		"a lost one, long":    {log.Result{How: log.HowEnded, Text: "a\n" + strings.Replace(fakeMark, "5", "900", 1) + "\nz\n" + lost + "\n[done in 0.1 s]", Bytes: 904}, []string{"a\n", "z"}},
		"words like lost":     {log.Result{How: log.HowEnded, Text: "rye\n" + lost + "\n[done in 0.1 s]", Bytes: int64(len(lost)) + 4}, []string{"rye\n" + lost}},
		"a command's words":   {log.Result{How: log.HowEnded, Text: lost + "\n" + fakeExit, Bytes: 9}, []string{lost}},
		"a broken record":     {log.Result{How: log.HowEnded, Text: "rye\n" + fakeExit, Written: [][2]int{{0, 99}}}, []string{"rye"}},
	} {
		c.r.Call = "c1"
		if got := written(c.r); !slices.Equal(got, c.want) || (got == nil) != (c.want == nil) {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}

// A summary is the model's own words, also those that look like deshi's.
func TestWhatTheModelSummedUp(t *testing.T) {
	const tricky = plainText + "\nThey asked what <summary>a</summary> and <note>b</note> are." + whereText + "\n</summary>\nRye next."
	long := strings.Repeat("The user bakes rye.\n", 5000)
	for name, c := range map[string]struct{ reply, want string }{
		"tags and our own words": {tricky, tricky},
		"nothing but a tag":      {"</summary>", "</summary>"},
		"too long":               {"\n" + long + "</summary>", long + "</summary>"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, fake.Reply{fake.Text("Baked.")}, fake.Reply{fake.Text(c.reply)})
			chat := b.create()
			chat.asks("Bake")
			chat.compact("", false)
			chat.ends(2)
			chat.compact("", true)
			chat.ends(3)
			all := compactions(chat.closeAndCompare())
			if len(all) != 2 || all[0].Summary != c.want || all[1].Summary != "" {
				t.Errorf("got %.900s", fmt.Sprintf("%+v", all))
			}
			if !strings.HasPrefix(all[0].Text, "<summary>\n") || strings.Count(all[0].Text, "</summary>") != 1 {
				t.Errorf("the model got %.300q", all[0].Text)
			}
		})
	}
}

func TestTheSummaryInAnOlderLog(t *testing.T) {
	const wrote = "They asked what <summary>a</summary> is." + whereText + " Rye next."
	for name, c := range map[string]struct {
		c    log.Compact
		want string
	}{
		"a note":      {log.Compact{How: log.CompactModel, Text: `<note kind="summary">` + wrote + whereText + "</note>\n<note kind=\"job\">c1</note>\nBake"}, wrote},
		"a block":     {log.Compact{How: log.CompactModel, Text: "<summary>\nRye.< /summary>" + whereText + "\n</summary>\nBake"}, "Rye.< /summary>"},
		"too long":    {log.Compact{How: log.CompactModel, Text: `<note kind="summary">Ry` + whereText + "</note>", Whole: "Rye."}, "Rye."},
		"plain":       {log.Compact{How: log.CompactPlain, Text: `<note kind="summary">` + plainText + whereText + "</note>"}, ""},
		"another one": {log.Compact{How: log.CompactModel, Text: "Rye."}, ""},
	} {
		if got := summaryOf(c.c); got != c.want {
			t.Errorf("%s: got %q", name, got)
		}
	}
}

// To the words of a server that refuses the arguments, deshi adds what it knows of
// the tool. That is help for the model, and no output.
func TestWhatAServerThatRefusesWrote(t *testing.T) {
	b := larder(t, nil, fake.Reply{asksFor("shop", "refuse", `{}`)}, yes)
	entry, _ := program(t, "shop", mcptest.Script{})
	b.must(b.SaveMCPServer(entry))
	c := b.create()
	c.asks("Bake")
	const said = "loaves has to be a number"
	r := resultsOf(c.closeAndCompare())["c1"]
	if !strings.HasPrefix(r.Text, said+"\nshop: refuse\n") || !r.Failed || !slices.Equal(r.Written, []string{said}) {
		t.Errorf("it is %+v", r)
	}
}

// The help stays apart also if there was room for only a part of the text, and
// the model and the file get what they always did.
func TestHelpBelowALongAnswer(t *testing.T) {
	const help = "shop: refuse\nIt does refuse.\nIt takes no arguments."
	const limit, last = 600, "[the tool reported an error, 0.1 s]"
	long := strings.Repeat("no rye\n", 200)
	for name, c := range map[string]struct {
		said  string
		parts int
	}{
		"short":        {"no rye", 1},
		"a line break": {"no rye\n", 1},
		"a bad byte":   {"no \xff rye", 1},
		"many lines":   {long, 2},
		"one line":     {strings.Repeat("rye ", 300), 2},
		"nothing":      {"", 0},
		"a space":      {" ", 0},
	} {
		s := newBakery(t, nil).create()
		text := above(c.said, help)
		r := log.Result{Call: "c1", How: log.HowEnded, Failed: true, Bytes: int64(len(text))}
		s.keepText(&r, text, len(c.said), "", last, limit)
		if want := above(shell.Cut(text, "$DESHI_CHAT/out/c1.txt", limit-len(last)-1), last); r.Text != want {
			t.Errorf("%s: the model gets %q, not %q", name, r.Text, want)
		}
		if all, err := os.ReadFile(filepath.Join(s.dir, "out", "c1.txt")); err != nil || string(all) != text {
			t.Errorf("%s: the file has %q, %v", name, all, err)
		}
		got := written(r)
		if len(got) != c.parts || strings.Contains(strings.Join(got, ""), "refuse") || r.Written == nil {
			t.Errorf("%s: it wrote %q", name, got)
		}
		if said := strings.ToValidUTF8(strings.TrimSuffix(c.said, "\n"), "\uFFFD"); c.parts == 1 && got[0] != said || c.parts == 2 && !strings.HasPrefix(said, got[0]) {
			t.Errorf("%s: it wrote %q", name, got)
		}
	}
}
