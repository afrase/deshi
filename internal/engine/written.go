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
		parts = writtenBefore(r)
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

// writtenBefore is for a record that doesn't say what the call wrote: one of an
// older log, or of a call that wrote nothing. What deshi put beside it is known
// by its place and the forms it had. What only looks like that is kept.
func writtenBefore(r log.Result) []string {
	if r.How == log.HowNotRun && r.Out == "" {
		return nil
	}
	text, _ := lastLine(r.Text)
	if job := r.Job(); job != "" {
		text = strings.TrimSuffix(r.Text, job)
	}
	if rest, line := lastLine(strings.TrimSuffix(text, "\n")); r.How == log.HowUnknown && line == shell.CutOff {
		text = rest // and below it was a line on processes that could not be ended
	}
	text = withoutPictures(text, r)

	// A cut says that all of it is in the call's own file.
	mark := " bytes left out. All of it is in " + strconv.Quote(view.Shown(outputFile(r.Call))) + " ...]"
	if r.Bytes > 0 && r.Bytes <= int64(len(text)) || !strings.Contains(text, mark) {
		return []string{text}
	}
	var parts []string
	at := 0
	for _, m := range regexp.MustCompile(`\[\.\.\. [0-9,]+`+regexp.QuoteMeta(mark)).FindAllStringIndex(text, -1) {
		parts = append(parts, text[at:m[0]])
		if at = m[1]; (m[0] == 0 || text[m[0]-1] == '\n') && strings.HasPrefix(text[at:], "\n") {
			at++ // the mark had a line of its own
		}
	}
	return append(parts, text[at:])
}

// withoutPictures takes the lines on the files of a call from the end of a text.
func withoutPictures(text string, r log.Result) string {
	files := slices.Clone(r.Named)
	for _, i := range r.Images {
		files = append(files, i.File)
	}
	for range files {
		rest, line := lastLine(strings.TrimSuffix(text, "\n"))
		if !slices.ContainsFunc(files, func(file string) bool {
			name := strconv.Quote(view.Shown(file))
			return strings.HasPrefix(line, "[image: "+name) || strings.HasPrefix(line, "[file: "+name)
		}) {
			break
		}
		text = rest
	}
	return text
}

// lastLine splits a text before its last line.
func lastLine(text string) (rest, line string) {
	i := strings.LastIndexByte(text, '\n') + 1
	return text[:i], text[i:]
}

// reason says why a call didn't run, broke off or was stopped, or why not all of
// its output is there. The line on how it went is deshi's own, and the last one.
func reason(r log.Result) string {
	if r.Written != nil && len(r.Written) == 0 { // so the first line is deshi's too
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
		return strings.Join(append(whys, whyMissed(r.Missed)...), "; ")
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
