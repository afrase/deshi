package engine

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/shell"
	"github.com/afrase/deshi/internal/view"
)

// The text of a result or a compaction is for the model. This file takes out of
// it what a host shows, so that no host has to know its form.

// written gives what the command or tool wrote itself, without the last line
// break: whether there was one, the text for the model doesn't always say.
func written(r log.Result) []string {
	parts, ok := partsOf(r)
	if !ok {
		parts = readOlder(r).parts
	}
	if n := len(parts); n > 0 {
		parts[n-1] = strings.TrimSuffix(parts[n-1], "\n")
	}
	if len(parts) == 1 && parts[0] == "" {
		return nil
	}
	return parts
}

// partsOf goes by what the record says, and says no if it doesn't.
func partsOf(r log.Result) (parts []string, ok bool) {
	at := 0
	for _, p := range r.Written {
		if p[0] < at || p[1] < p[0] || p[1] > len(r.Text) {
			return nil, false
		}
		at = p[1]
		parts = append(parts, r.Text[p[0]:p[1]])
	}
	return parts, r.Written != nil
}

// older is what a host shows of a result whose record doesn't say what the call
// wrote: one of an older log, or of a call that wrote nothing. What deshi put
// beside it is known by its place, the forms it had, and the number of bytes that
// the call wrote. What may be either is kept as the call's.
type older struct {
	parts  []string
	unread string // why there is no output
	missed []log.Missed
}

func readOlder(r log.Result) older {
	if r.How == log.HowNotRun && r.Out == "" {
		return older{}
	}
	text, last := lastLine(r.Text)
	if job := r.Job(); job != "" {
		text = strings.TrimSuffix(r.Text, job)
	}
	if rest, line := lastLine(strings.TrimSuffix(text, "\n")); r.How == log.HowUnknown && line == shell.CutOff {
		text = rest // and below it was a line on processes that could not be ended
	}
	if why, ok := unreadIn(text, r); ok {
		return older{unread: why}
	}
	text, missed := withoutPictures(text, last, r)
	marks, size := marksIn(text, r)
	if !isCut(text, marks, size, r) {
		return older{parts: []string{text}, missed: missed}
	}
	var parts []string
	at := 0
	for _, m := range marks {
		parts = append(parts, text[at:m[0]])
		at = m[1]
	}
	return older{parts: append(parts, text[at:]), missed: missed}
}

// unreadIn finds the line that stood in place of an output that could not be read.
// A command can write that line too, but then it has as many bytes. Of a command
// that a crash cut off nobody has counted them.
func unreadIn(text string, r log.Result) (why string, ok bool) {
	line, whole := strings.CutSuffix(text, "]\n")
	why, ok = strings.CutPrefix(line, "["+shell.Unreadable)
	if !ok || !whole || strings.Contains(why, "\n") || r.How == log.HowUnknown || mayBeAll(text, r) {
		return "", false
	}
	return shell.Unreadable + why, true
}

// marksIn finds the marks of a cut, which say that all of it is in the call's own
// file. size is how long the text would be with these marks if they are deshi's.
func marksIn(text string, r log.Result) (marks [][2]int, size int64) {
	mark := " bytes left out. All of it is in " + strconv.Quote(view.Shown(outputFile(r.Call))) + " ...]"
	size = r.Bytes
	if !strings.Contains(text, mark) {
		return nil, size
	}
	for _, m := range regexp.MustCompile(`\[\.\.\. ([0-9,]+)`+regexp.QuoteMeta(mark)).FindAllStringSubmatchIndex(text, -1) {
		start, end := m[0], m[1]
		if (start == 0 || text[start-1] == '\n') && strings.HasPrefix(text[end:], "\n") {
			end++ // it had a line of its own
		}
		left, _ := strconv.ParseInt(strings.ReplaceAll(text[m[2]:m[3]], ",", ""), 10, 64)
		marks, size = append(marks, [2]int{start, end}), size-left+int64(end-start)
	}
	return marks, size
}

// spans gives the fewest and the most bytes that a text can stand for. In place of
// a bad byte it has a character of three, which can be the call's own too. The
// last line break may be deshi's.
func spans(text string) (least, most int64) {
	most = int64(len(text))
	return most - 2*int64(strings.Count(text, "\uFFFD")) - 1, most
}

// isCut says if the marks in a text are deshi's. They are if the call wrote more
// than there is. Bad bytes can hide that, as they are longer in the text. Then the
// marks have to account for each byte.
func isCut(text string, marks [][2]int, size int64, r log.Result) bool {
	least, most := spans(text)
	switch {
	case len(marks) == 0:
		return false
	case r.Bytes == 0, r.Bytes > most: // nobody has counted them, or some are missing
		return true
	default:
		return least < most-1 && (size == least || size == least+1)
	}
}

// mayBeAll says if a text can be all that the call wrote, cut or not.
func mayBeAll(text string, r log.Result) bool {
	least, most := spans(text)
	_, size := marksIn(text, r)
	return least <= r.Bytes && r.Bytes <= most || least <= size && size <= most
}

// withoutPictures takes the lines on the images and files of a call from the end
// of a text, and gives those that something went wrong with.
func withoutPictures(text, last string, r log.Result) (rest string, missed []log.Missed) {
	files := slices.Clone(r.Named)
	for _, i := range r.Images {
		files = append(files, i.File)
	}
	defer func() { slices.Reverse(missed) }() // it goes from the last to the first

	// Each file has one line. What stands between two of them is deshi's too.
	for left := len(files); left > 0; {
		upper, line := lastLine(strings.TrimSuffix(text, "\n"))
		lost, isLost := lostIn(line)
		isFile := slices.ContainsFunc(files, func(file string) bool {
			name := strconv.Quote(view.Shown(file))
			return strings.HasPrefix(line, "[image: "+name) || strings.HasPrefix(line, "[file: "+name)
		})
		_, why, notShown := strings.Cut(strings.TrimSuffix(line, "]"), ", not shown: ")
		switch {
		case isLost:
			missed = append(missed, lost)
		case !isFile:
			return text, missed
		case notShown && !strings.HasSuffix(line, ", shown below]"):
			missed = append(missed, log.Missed{Why: why})
			fallthrough
		default:
			left--
		}
		text = upper
	}

	// Above them the tool may have written such a line itself. So only as many go
	// as leave what can be all that it wrote.
	if r.How != log.HowEnded || !strings.HasPrefix(last, "[done in ") && !strings.HasPrefix(last, "[the tool reported an error, ") {
		return text, missed
	}
	more := missed
	for rest = text; rest != "" && !mayBeAll(rest, r); {
		upper, line := lastLine(strings.TrimSuffix(rest, "\n"))
		lost, isLost := lostIn(line)
		if !isLost {
			return text, missed
		}
		rest, more = upper, append(more, lost)
	}
	return rest, more
}

// lostIn reads the line on an image or a file that could not be kept.
func lostIn(line string) (lost log.Missed, ok bool) {
	return log.Missed{File: line == notKept(true)}, line == notKept(true) || line == notKept(false)
}

// lastLine splits a text before its last line.
func lastLine(text string) (rest, line string) {
	i := strings.LastIndexByte(text, '\n') + 1
	return text[:i], text[i:]
}

// reason says why a call didn't run, broke off or was stopped, or why not all of
// its output is there. The line on how it went is deshi's own, and the last one.
func reason(r log.Result) string {
	missed := r.Missed
	if r.Written == nil {
		old := readOlder(r)
		if old.unread != "" {
			return old.unread
		}
		missed = old.missed
	} else if len(r.Written) == 0 { // so the first line is deshi's too
		if why, ok := strings.CutPrefix(r.Text, "["+shell.Unreadable); ok {
			why, _, _ = strings.Cut(why, "]\n")
			return shell.Unreadable + why
		}
	}
	_, line := lastLine(r.Text)
	switch r.How {
	case log.HowRunning:
		return ""
	case log.HowEnded:
		var whys []string
		if _, why, ok := strings.Cut(line, ". "+shell.NotAllKept); ok {
			why, _, _ = strings.Cut(strings.TrimSuffix(why, "]"), ". "+shell.LeftRunning)
			whys = append(whys, "not all of its output was kept"+why)
		}
		return strings.Join(append(whys, whyMissed(missed)...), "; ")
	}
	switch line {
	case shell.CutOff:
		return "the program restarted"
	case stoppedByFault, cutOffByFault:
		return "a fault in the program"
	}
	line = strings.TrimSuffix(strings.TrimPrefix(line, "["), "]")
	line = strings.TrimSuffix(line, ". "+maybeDone)
	switch {
	case strings.HasPrefix(line, "stopped by the user"):
		return ""
	case strings.HasPrefix(line, "no answer after "), strings.HasPrefix(line, "these processes could not be ended: "):
		return line
	}
	if why, ok := strings.CutPrefix(line, "stopped, but "); ok {
		return why
	}
	_, why, _ := strings.Cut(line, ": ")
	return why
}

// whyMissed says what went wrong with the images and files of a call: once for
// all with the same fault, in the order that they came in.
func whyMissed(missed []log.Missed) []string {
	var whys []string
	count := make(map[log.Missed]int)
	for _, m := range missed {
		count[m]++
	}
	for _, m := range missed {
		n := count[m]
		if n == 0 { // it was said
			continue
		}
		delete(count, m)
		kind, what, was := "image", "an image", " was"
		if m.File {
			kind, what = "file", "a file"
		}
		if n > 1 {
			what, was = fmt.Sprintf("%d %ss", n, kind), " were"
		}
		if m.Why == "" {
			whys = append(whys, what+" could not be kept")
		} else {
			whys = append(whys, what+was+" not shown to the model: "+m.Why)
		}
	}
	return whys
}

// summaryOf gives what the model wrote.
func summaryOf(c log.Compact) string {
	switch {
	case c.How != log.CompactModel:
		return ""
	case c.Whole != "":
		return c.Whole
	default:
		return summaryIn(c.Text)
	}
}

// summaryIn finds the summary in the message that the model goes on from. The
// second form is that of older logs. In both nothing before the end of the block
// can look like it.
func summaryIn(text string) string {
	for _, block := range [][2]string{{"<summary>\n", "\n</summary>"}, {`<note kind="summary">`, "</note>"}} {
		if rest, ok := strings.CutPrefix(text, block[0]); ok {
			body, _, _ := strings.Cut(rest, block[1])
			return strings.TrimSpace(strings.TrimSuffix(body, whereText))
		}
	}
	return ""
}
