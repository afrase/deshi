package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/afrase/deshi"
)

// drawn gives what the events look like, with all opened or nothing.
func drawn(open bool, bodies ...deshi.Body) string {
	t := newTranscript()
	for i, b := range bodies {
		t.take(deshi.Event{N: int64(i + 1), Body: b})
	}
	var lines []string
	for _, b := range t.blocks {
		b.toggle(open)
		lines = append(lines, b.lines(90, false)...)
	}
	return ansi.Strip(strings.Join(lines, "\n"))
}

func TestAVoidRequestLeavesOnlyTheReason(t *testing.T) {
	got := drawn(false,
		deshi.TurnStarted{Turn: 1}, deshi.RequestStarted{For: "turn"}, deshi.Text{Request: 2, Text: "The rye is"},
		deshi.RequestVoid{Request: 2, Error: deshi.Error{Kind: deshi.KindBroken, Message: "it broke"}, Again: time.Now()},
		deshi.RequestStarted{For: "turn"}, deshi.Text{Request: 5, Text: "The r"}, deshi.Reply{Request: 5, Text: "The rye is done."},
		deshi.TurnEnded{Turn: 1, How: "done"})
	if strings.Count(got, "The r") != 1 || !strings.Contains(got, "it broke. Trying again") || !strings.Contains(got, "The rye is done.") {
		t.Errorf("got\n%s", got)
	}
}

func TestASummaryIsNoReply(t *testing.T) {
	got := drawn(false,
		deshi.TurnStarted{Turn: 1, Cause: "compact"}, deshi.RequestStarted{For: "compact"}, deshi.Text{Request: 2, Text: "They bake rye."},
		deshi.Compacted{Request: 2, By: "user", How: "model", Text: "They bake rye.", Before: 12_345, After: 678}, deshi.TurnEnded{Turn: 1, How: "done"})
	if strings.Contains(got, "They bake rye.") || !strings.Contains(got, "+ The chat was made shorter: 12.3k tokens became 678") {
		t.Errorf("got\n%s", got)
	}
}

func TestWhatTheServerRefusedIsTold(t *testing.T) {
	got := drawn(false, deshi.OptionsChanged{Connection: "work", Model: "baker-1", Refused: "max", Effort: "high"},
		deshi.OptionsChanged{Connection: "work", Model: "baker-1", Refused: "high"})
	for _, want := range []string{"effort max. It goes on with effort high", "effort high. It goes on with the server's default"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
}

func TestTheOutputOfAJobIsMoreThanItsResult(t *testing.T) {
	exit := 1
	events := []deshi.Body{
		deshi.Reply{Request: 1, Calls: []deshi.Call{{Call: "c1", Command: "make oven\nmake rye"}}}, deshi.CommandStarted{Call: "c1", Command: "make oven\nmake rye"},
		deshi.Output{Call: "c1", Data: []byte("warm\n")}, deshi.CommandResult{Call: "c1", How: "running", Text: "warm, and it goes on"},
		deshi.Output{Call: "c1", Offset: 90, Data: []byte("hot\n")},
	}
	if got := drawn(true, events...); !strings.Contains(got, "c1 in the background") || !strings.Contains(got, "make rye") || !strings.Contains(got, "[...]\n  hot") {
		t.Errorf("got\n%s", got)
	}
	if got := drawn(false, append(events, deshi.CommandEnded{Call: "c1", How: "ended", Exit: &exit, Took: time.Minute})...); !strings.Contains(got, "[exit 1, 1m0s]") {
		t.Errorf("got\n%s", got)
	}
}

func TestATailIsTheEnd(t *testing.T) {
	var out tail
	piece := bytes.Repeat([]byte("rye\n"), 1024)
	for i := range 100 {
		out.add(int64(i*len(piece)), piece)
	}
	out.add(out.next, []byte("done"))
	if len(out.data) > 2*maxTail || !bytes.HasSuffix(out.data, []byte("rye\ndone")) || bytes.Contains(out.data, []byte("[...]")) {
		t.Errorf("it keeps %d bytes, which end with %q", len(out.data), out.data[len(out.data)-20:])
	}
}

func TestPlainTextGivesTheTerminalNoOrders(t *testing.T) {
	for text, want := range map[string]string{
		"\x1b]0;mine\x07rye\x1b[2J":   "rye",
		"\u009b31mrye\x00\x08":        "31mrye",
		"10%\r50%\r100%\r\nbaked\r\n": "100%\nbaked\n",
		"a\tb":                        "a    b",
	} {
		if got := plain(text); got != want {
			t.Errorf("%q became %q, not %q", text, got, want)
		}
	}
}

func TestACommandHidesNothing(t *testing.T) {
	for _, open := range []bool{false, true} {
		got := drawn(open, deshi.Reply{Request: 1, Calls: []deshi.Call{{Call: "c1", Command: "rm -r rye\r\x1b[2Kecho\u202e oats"}}})
		if !strings.Contains(got, "$ rm -r rye␍␛[2Kecho<U+202E> oats [waiting]") {
			t.Errorf("got\n%s", got)
		}
	}
}

func TestCostsAreKeptApart(t *testing.T) {
	usage := deshi.Usage{Cost: 0.5, Estimate: 0.001}
	for want, got := range map[string]string{
		"$0.50 + about $0.0010 + 1 requests without a price": costOf(deshi.Totals{Usage: usage, Requests: 3, Unpriced: 1}, false),
		"cost unknown":                         costOf(deshi.Totals{Requests: 1, Unpriced: 1}, false),
		"$0":                                   costOf(deshi.Totals{Requests: 1}, false),
		"your plan":                            costOf(deshi.Totals{Requests: 1, Unpriced: 1}, true),
		"your plan, at API prices about $1.00": costOf(deshi.Totals{Usage: deshi.Usage{Estimate: 1}, Requests: 1}, true),
	} {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

// Who embeds deshi, or uses its command, gets none of what only the screen needs. And
// the screen uses nothing that another program couldn't.
func TestTheScreenStaysApart(t *testing.T) {
	read := func(name string) string {
		data, err := os.ReadFile(filepath.FromSlash(name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	library := read("../../../go.mod") + read("../../../go.sum")
	needs := 0
	for line := range strings.Lines(read("../../go.mod")) {
		path, version, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok || !strings.Contains(path, "/") || strings.Contains(version, "// indirect") || path == "github.com/afrase/deshi" {
			continue
		}
		if needs++; strings.Contains(library, path) {
			t.Errorf("the library needs %s", path)
		}
	}
	if needs < 3 {
		t.Errorf("only %d modules were found in go.mod", needs)
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		if strings.Contains(read(name), `"github.com/afrase/deshi/`+"internal/") {
			t.Errorf("%s uses what is internal to deshi", name)
		}
	}
}

func TestWrongCalls(t *testing.T) {
	out, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close() //nolint:errcheck // nobody reads it after this
	for want, args := range map[string][]string{
		"CONNECTION/MODEL":      {"--model", "baker-1"},
		"don't go together":     {"--resume", "x", "--folder", "y"},
		"one argument too many": {"bake"},
		"-bake":                 {"--bake"},
	} {
		var errs bytes.Buffer
		if code := run(t.Context(), args, out, &errs); code != exitUsage || !strings.Contains(errs.String(), want) {
			t.Errorf("%q: exit %d, %s", args, code, &errs)
		}
	}
	var errs bytes.Buffer
	if code := run(t.Context(), nil, out, &errs); code != exitFailed || !strings.Contains(errs.String(), "needs a terminal") {
		t.Errorf("without a terminal: exit %d, %s", code, &errs)
	}
	if code := run(t.Context(), []string{"--help"}, out, &errs); code != 0 {
		t.Errorf("--help: exit %d", code)
	}
}
