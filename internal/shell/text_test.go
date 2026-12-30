package shell

import (
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

const shown = "$DESHI_CHAT/out/c6.txt"

// written is a file with this output.
func written(t *testing.T, output string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "c6.txt")
	if err := os.WriteFile(path, []byte(output), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLastLine(t *testing.T) {
	s := time.Second
	tests := []struct {
		r    Result
		want string
	}{
		{Result{How: Ended, Took: 3200 * time.Millisecond, Bytes: 5}, "[exit 0, 3.2 s]"},
		{Result{How: Ended, Took: 100 * time.Millisecond}, "[no output, exit 0, 0.1 s]"},
		{Result{How: Ended, Took: 12 * s, Exit: 137, Signal: 9}, "[ended by signal 9, exit 137, 12.0 s]"},
		{
			Result{How: Ended, Took: 100 * time.Millisecond, Bytes: 5, Groups: []int{4242}},
			"[exit 0, 0.1 s. It left processes running. To stop them: kill -- -4242]",
		},
		{
			Result{How: Ended, Took: 100 * time.Millisecond, Bytes: 5, Groups: []int{4242, 4250}},
			"[exit 0, 0.1 s. It left processes running. To stop them: kill -- -4242 -4250]",
		},
		{Result{How: Stopped, Took: 41 * s}, "[stopped by the user after 41 s]"},
		{Result{How: Stopped, Took: 41 * s, Stuck: []int{4260}}, "[stopped, but process 4260 could not be ended]"},
		{Result{How: Stopped, Took: 41 * s, Stuck: []int{4260, 4261}}, "[stopped, but processes 4260, 4261 could not be ended]"},
		{Result{How: Stopped, Took: 41 * s, Reason: "the disk is full"}, "[stopped after 41 s: the disk is full]"},
		{Result{How: Ended, Took: s, Exit: 3, Reason: "the disk is full"}, "[exit 3, 1.0 s. Not all of its output was kept: the disk is full]"},
		{
			Result{How: Stopped, Took: 41 * s, Reason: "the disk is full", Stuck: []int{4260}},
			"[stopped after 41 s: the disk is full, but process 4260 could not be ended]",
		},
	}
	if got := (Result{How: Running, Groups: []int{4242, 4250}}).StopLine(); got != "kill -- -4242 -4250" {
		t.Errorf("stop: %q", got)
	}
	for _, tt := range tests {
		if got := tt.r.LastLine(); got != tt.want {
			t.Errorf("got  %s\nwant %s", got, tt.want)
		}
	}

	if got, want := NotStarted(errors.New("the folder /src/shop is gone")), "[could not start: the folder /src/shop is gone]"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	if got, want := NotRunArguments(`{"command": "cat > a.t`, "have no command"), `[not run: the arguments were not valid JSON: {"command": "cat > a.t]`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	if got, want := NotRunArguments(`{"wait": 3}`, "have no command"), `[not run: the arguments have no command: {"wait": 3}]`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	if got := NotRunArguments("a\nb"+strings.Repeat("é", 500), ""); len(got) > 300 || strings.Contains(got, "\n") || !utf8.ValidString(got) {
		t.Errorf("got %q", got)
	}
}

func TestShortOutput(t *testing.T) {
	const last = "[exit 0, 1.0 s]"
	for out, want := range map[string]string{
		"":      last,
		"rye\n": "rye\n[exit 0, 1.0 s]",
		"rye":   "rye\n[exit 0, 1.0 s]",
		"\n":    "\n[exit 0, 1.0 s]",
	} {
		if got, _ := Text(written(t, out), shown, last, MaxText); got != want {
			t.Errorf("%q gave %q", out, got)
		}
	}

	got, kept := Text(filepath.Join(t.TempDir(), "c6.txt"), shown, last, MaxText)
	if want := "[its output can't be read: no such file or directory]\n[exit 0, 1.0 s]"; got != want || kept == nil || len(kept) != 0 {
		t.Errorf("without its file: %q, %v", got, kept)
	}
}

var markRE = regexp.MustCompile(`\[\.\.\. ([0-9,]+) bytes left out\. All of it is in "\$DESHI_CHAT/out/c6\.txt" \.\.\.\]`)

// partsOf gives the parts of a text that stand there.
func partsOf(text string, kept [][2]int) (parts []string) {
	for _, p := range kept {
		parts = append(parts, text[p[0]:p[1]])
	}
	return parts
}

// leftOut adds up what the marks in text say.
func leftOut(t *testing.T, text string) (total, marks int) {
	t.Helper()
	for _, m := range markRE.FindAllStringSubmatch(text, -1) {
		n, err := strconv.Atoi(strings.ReplaceAll(m[1], ",", ""))
		if err != nil {
			t.Fatal(err)
		}
		total += n
		marks++
	}
	return total, marks
}

func TestCutLines(t *testing.T) {
	var all strings.Builder
	for i := range 200_000 {
		all.WriteString("loaf " + strconv.Itoa(i) + "\n")
	}
	for _, output := range []string{all.String(), all.String()[:100_000]} {
		cut, err := cutFile(written(t, output), shown, MaxText)
		if err != nil {
			t.Fatal(err)
		}
		got := string(cut.text)
		at := markRE.FindStringIndex(got)
		if at == nil {
			t.Fatal("no mark")
		}
		head, tail := got[:at[0]], got[at[1]+1:]
		// Whole lines, from both ends, and about half from each.
		if !strings.HasPrefix(output, head) || !strings.HasSuffix(head, "\n") ||
			!strings.HasSuffix(output, "\n"+tail) || !strings.HasPrefix(tail, "loaf ") && output[len(output)-1] == '\n' {
			t.Errorf("head ends %q, tail begins %q", head[len(head)-20:], tail[:20])
		}
		if len(head) < MaxText/2-200 || len(tail) < MaxText/2-200 || len(got) > MaxText {
			t.Errorf("head %d, tail %d, together %d", len(head), len(tail), len(got))
		}
		if n, _ := leftOut(t, got); n != len(output)-len(head)-len(tail) {
			t.Errorf("says %d left out of %d", n, len(output))
		}
		if parts := partsOf(got, cut.kept); !slices.Equal(parts, []string{head, tail}) {
			t.Errorf("%d parts at %v", len(parts), cut.kept)
		}
	}
}

// A line is only cut if the output as a whole is too long.
func TestLongLine(t *testing.T) {
	line := "START" + strings.Repeat("x", 5000) + "END"
	fits := line + "\n" + strings.Repeat("y", MaxText-len(line)-1)
	for _, output := range []string{line, line + "\n", "one\n" + line + "\nthree\n", fits} {
		if got, err := cutFile(written(t, output), shown, MaxText); string(got.text) != output || len(got.kept) != 1 || err != nil {
			t.Errorf("of %d bytes there are %d in %d parts, %v", len(output), len(got.text), len(got.kept), err)
		}
	}
	if got, err := cutFile(written(t, fits+"y"), shown, MaxText); err != nil || len(got.text) > 2*maxLine+200 {
		t.Errorf("one byte more gives %d, %v", len(got.text), err)
	}
	for _, size := range []int{MaxText + 1, 50_000, 10 << 20} {
		line := "START" + strings.Repeat("x", size-8) + "END"
		for _, output := range []string{line, line + "\n", "one\n" + line + "\nthree\n"} {
			cut, err := cutFile(written(t, output), shown, MaxText)
			if err != nil {
				t.Fatal(err)
			}
			got := string(cut.text)
			if !strings.Contains(got, "START") || !strings.Contains(got, "END") || len(got) > 2*maxLine+200 {
				t.Errorf("%d: %d bytes: %.100s", size, len(got), got)
			}
			if n, marks := leftOut(t, got); marks != 1 || n < size-maxLine || n >= size {
				t.Errorf("%d: %d marks say %d left out", size, marks, n)
			}
		}
	}
}

// Whatever a command writes, the text is within its limit, readable, and
// keeps both ends.
func TestCutAnything(t *testing.T) {
	seed := rand.Uint64() //nolint:gosec // sample data
	t.Logf("seed %d", seed)
	random := rand.New(rand.NewPCG(seed, 0)) //nolint:gosec // sample data
	parts := []string{"\x00", "\xff", "é", "\xe2\x82", "\xe6\xbc\xa2", "\n", "\n\n", "flour ", strings.Repeat("y", 700), strings.Repeat("\x00", 900)}
	for range 100 {
		var b strings.Builder
		size := random.IntN(3 * readSpan)
		if random.IntN(2) == 0 {
			size = random.IntN(6000)
		}
		weight := 1 + random.IntN(len(parts))
		for b.Len() < size {
			b.WriteString(parts[random.IntN(weight)])
		}
		limit := 700 + random.IntN(MaxText)
		got, kept := Text(written(t, b.String()), shown, CutOff, limit)
		if len(got) > min(limit, MaxText) {
			t.Fatalf("%d bytes with a limit of %d", len(got), limit)
		}
		if !utf8.ValidString(got) || strings.ContainsRune(got, 0) {
			t.Fatalf("not readable: %q", got)
		}
		n, marks := leftOut(t, got)
		if n > b.Len() {
			t.Fatalf("says %d left out of %d", n, b.Len())
		}
		// All but the parts is ours: the marks, line breaks and the last line.
		parts := partsOf(got, kept)
		rest := got
		for _, p := range slices.Backward(kept) {
			rest = rest[:p[0]] + rest[p[1]:]
		}
		if len(parts) != marks+1 || strings.Trim(markRE.ReplaceAllString(rest, ""), "\n") != CutOff {
			t.Fatalf("%d marks, %d parts, and beside them %q", marks, len(parts), rest)
		}
		if marks == 0 {
			if whole, _ := front([]byte(b.String()), 3*b.Len()); !strings.HasPrefix(got, whole) {
				t.Fatalf("something of %d bytes is missing, and nothing says so", b.Len())
			}
			continue
		}
		for line := range strings.Lines(got) {
			if len(line) > maxLine+1 {
				t.Fatalf("a line of %d bytes", len(line))
			}
		}
	}
}

// Of a text that goes on in other words, only the parts of its own start count,
// however it was cut and whatever bytes it has.
func TestPartsOfTheStart(t *testing.T) {
	seed := rand.Uint64() //nolint:gosec // sample data
	t.Logf("seed %d", seed)
	random := rand.New(rand.NewPCG(seed, 0)) //nolint:gosec // sample data
	some := func(size int) string {
		var b strings.Builder
		for b.Len() < size {
			b.WriteString([]string{"rye ", "\xff", "\x00", "é", "\n", strings.Repeat("y", 300)}[random.IntN(6)])
		}
		return b.String()
	}
	for range 300 {
		own, limit := some(random.IntN(5000)), 200+random.IntN(8000)
		text := own + "\n" + some(random.IntN(5000))
		cut, all := Parts(text, shown, len(text), limit)
		same, kept := Parts(text, shown, len(own), limit)
		if same != cut {
			t.Fatal("whose words they are changes the text")
		}
		// Walk through both: a part, then as many bytes as its mark says.
		left, _ := front([]byte(own), 3*len(own))
		whole, _ := front([]byte(text), 3*len(text))
		at := 0
		for i, part := range partsOf(cut, kept) {
			full := cut[all[i][0]:all[i][1]]
			from := strings.Index(whole[at:], full)
			if kept[i][0] != all[i][0] || !strings.HasPrefix(full, part) || from < 0 {
				t.Fatalf("part %d is %q of %q", i, part, full)
			}
			if part != full && i != len(kept)-1 {
				t.Fatalf("part %d of %d ends too soon", i, len(kept))
			}
		}
		_, marks := leftOut(t, cut)
		if marks == 0 && (len(kept) > 1 || strings.Join(partsOf(cut, kept), "") != left) {
			t.Fatalf("all of it is there, but of %q it gives %q", left, partsOf(cut, kept))
		}
	}

	const help = "\nshop: slice\nIt slices."
	long := strings.Repeat("rye\n", 300)
	for name, c := range map[string]struct {
		own, rest string
		want      []string
	}{
		"nothing":               {"", help, nil},
		"before the cut":        {"no", "\n" + long, []string{"no"}},
		"up to the cut":         {long[:len(long)-1], help, nil},
		"cut, and all the rest": {long, long, nil},
	} {
		cut, kept := Parts(c.own+c.rest, shown, len(c.own), 400)
		got := partsOf(cut, kept)
		if c.want != nil && !slices.Equal(got, c.want) || kept == nil || c.own == "" && len(got) != 0 {
			t.Errorf("%s: got %q", name, got)
		}
		if len(c.own) == len(long) && (len(got) != 2 || got[1] != "" || !strings.HasPrefix(long, got[0])) {
			t.Errorf("%s: got %q", name, got)
		}
		if strings.Contains(strings.Join(got, ""), "slice") {
			t.Errorf("%s: it has the help: %q", name, got)
		}
	}
}

func TestCut(t *testing.T) {
	long := strings.Repeat("x", 3000)
	if got := Cut(long+"\ny", shown, 3002); got != long+"\ny" {
		t.Errorf("what fits was cut to %q", got)
	}
	for _, limit := range []int{-10, 0, 50, 200, 2000} {
		text := "first\n" + long + "\n" + long + "\nlast"
		got := Cut(text, shown, limit)
		if len(got) > max(limit, 120) || !strings.Contains(got, "bytes left out. All of it is in \""+shown+"\"") {
			t.Errorf("at %d it was cut to %q", limit, got)
		}
		if limit >= 200 && (!strings.HasPrefix(got, "first\n") || !strings.HasSuffix(got, "last")) {
			t.Errorf("at %d its ends are gone: %q", limit, got)
		}
	}
}
