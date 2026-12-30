package shell

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// MaxText is the most a model gets of one command, in bytes.
const MaxText = 32 << 10

const (
	maxLine  = 2000      // a longer line of an output that is too long is cut inside
	readSpan = 256 << 10 // how much of a large file is read at each end
)

// What a call gets whose command did not run, or whose end nobody saw.
const (
	NotRunStopped = "[not run: the user pressed Stop]"
	NotRunBehind  = "[not run: the command before it is still running]"
	NotRunCut     = "[not run: the reply was cut at its length limit]"
	CutOff        = "[cut off when the program restarted. It may or may not have finished. Check before you run it again]"
)

// Parts of the lines below that say why an output isn't there, or not all of it.
const (
	Unreadable  = "its output can't be read: "
	NotAllKept  = "Not all of its output was kept"
	LeftRunning = "It left processes running"
)

// NotStarted is what a call gets when Start failed.
func NotStarted(err error) string {
	return "[could not start: " + err.Error() + "]"
}

// NotRunArguments is what a call gets whose arguments were no use. It quotes
// the start of them. wrong says what is the matter if they are valid JSON.
func NotRunArguments(received, wrong string) string {
	start, _ := front([]byte(received), 200)
	what := "were not valid JSON"
	if json.Valid([]byte(received)) {
		what = wrong
	}
	return "[not run: the arguments " + what + ": " + strings.NewReplacer("\r", " ", "\n", " ").Replace(start) + "]"
}

// Text is what the model gets: the output in the file at path, cut in the
// middle if it is long, and a footer that says how the command stands. It
// has at most limit bytes, and never more than MaxText. shown is the file as
// the model is told of it. kept is as Parts gives it for all of it, and never nil.
func Text(path, shown, last string, limit int) (text string, kept [][2]int) {
	limit = min(limit, MaxText) - len(last) - 1 // and a newline
	output, err := cutFile(path, shown, limit)
	if err != nil {
		return "[" + Unreadable + plain(err) + "]\n" + last, [][2]int{}
	}
	if len(output.text) > 0 && !bytes.HasSuffix(output.text, []byte("\n")) {
		output.add("\n")
	}
	return string(output.text) + last, output.kept
}

// LastLine describes a foreground result. The harness supplies a job
// block instead when it hands a command to the background.
func (r Result) LastLine() string {
	if r.How == Stopped {
		return stoppedLine(r)
	}

	line := fmt.Sprintf("exit %d", r.Exit)
	switch {
	case r.Signal != 0:
		line = fmt.Sprintf("ended by signal %d, exit %d", r.Signal, r.Exit)
	case r.Bytes == 0 && r.Reason == "":
		line = "no output, " + line
	}
	line += fmt.Sprintf(", %.1f s", r.Took.Seconds())
	if r.Reason != "" {
		line += ". " + NotAllKept + ": " + r.Reason
	}
	if len(r.Groups) > 0 {
		line += ". " + LeftRunning + ". To stop them: " + r.StopLine()
	}
	return "[" + line + "]"
}

func stoppedLine(r Result) string {
	stuck := ""
	if len(r.Stuck) > 0 {
		pids := make([]string, len(r.Stuck))
		for i, pid := range r.Stuck {
			pids[i] = strconv.Itoa(pid)
		}
		word := "process "
		if len(pids) > 1 {
			word = "processes "
		}
		stuck = ", but " + word + strings.Join(pids, ", ") + " could not be ended"
	}
	switch {
	case r.Reason != "":
		return fmt.Sprintf("[stopped after %.0f s: %s%s]", r.Took.Seconds(), r.Reason, stuck)
	case stuck != "":
		return "[stopped" + stuck + "]"
	default:
		return fmt.Sprintf("[stopped by the user after %.0f s]", r.Took.Seconds())
	}
}

// StopLine targets the process groups observed at handoff.
func (r Result) StopLine() string {
	if len(r.Groups) == 0 {
		return ""
	}
	var line strings.Builder
	line.WriteString("kill --")
	for _, group := range r.Groups {
		fmt.Fprintf(&line, " -%d", group)
	}
	return line.String()
}

// cutting is a text of which something may be left out.
type cutting struct {
	text []byte
	kept [][2]int // the start and the end in text of what is as it was
	left []int64  // how many bytes were left out before each of kept
}

// add adds words of our own.
func (c *cutting) add(text string) { c.text = append(c.text, text...) }

// keep adds a part of the text.
func (c *cutting) keep(text string) {
	c.join(cutting{text: []byte(text), kept: [][2]int{{0, len(text)}}, left: []int64{0}})
}

// omit adds a mark for so many bytes. It stands between two parts, whatever is
// left of them.
func (c *cutting) omit(mark string, left int64) {
	if len(c.kept) == 0 {
		c.keep("")
	}
	c.add(mark)
	c.kept, c.left = append(c.kept, [2]int{len(c.text), len(c.text)}), append(c.left, left)
}

// join adds another cutting. Two parts with nothing between them become one.
func (c *cutting) join(other cutting) {
	at := len(c.text)
	c.text = append(c.text, other.text...)
	for i, part := range other.kept {
		start, end := at+part[0], at+part[1]
		if n := len(c.kept); n > 0 && c.kept[n-1][1] == start {
			c.kept[n-1][1] = end
		} else {
			c.kept, c.left = append(c.kept, [2]int{start, end}), append(c.left, other.left[i])
		}
	}
}

// startOf gives what is left of the start of the data, of which the cutting has
// all. If the start ends where something was left out, its last part is empty.
func (c *cutting) startOf(start []byte) [][2]int {
	kept := [][2]int{}
	for i, part := range c.kept {
		if len(start) == 0 {
			break
		}
		start = start[min(c.left[i], int64(len(start))):]
		text, used := front(start, part[1]-part[0]) // a bad byte is longer in the cutting
		kept, start = append(kept, [2]int{part[0], part[0] + len(text)}), start[used:]
	}
	return kept
}

// cutter cuts output to a size and says where the whole of it is.
type cutter struct {
	shown string
	line  int // the most bytes of one line
}

// Cut gives a text as it is or, if it has more than limit bytes, its start and
// its end with a line between them that says that all of it is in shown.
func Cut(text, shown string, limit int) string {
	cut, _ := Parts(text, shown, 0, limit)
	return cut
}

// Parts is Cut, and gives the start and the end in cut of each part that is left
// of the first own bytes of the text. Between two of them something was left out.
// One at an end may be empty. If own is 0 there are none.
func Parts(text, shown string, own, limit int) (cut string, kept [][2]int) {
	c := cutter{shown: shown, line: limit}.middle([]byte(text), nil, int64(len(text)), limit)
	if own < len(text) {
		c.kept = c.startOf([]byte(text[:own]))
	}
	return string(c.text), c.kept
}

// cutFile is Cut for a file. If it has more than limit bytes its long lines are cut
// first, which may be enough.
func cutFile(path, shown string, limit int) (cutting, error) {
	head, tail, size, err := readEnds(path)
	if err != nil {
		return cutting{}, err
	}
	return cutter{shown: shown, line: maxLine}.middle(head, tail, size, limit), nil
}

// middle cuts what has size bytes. head is all of it, or tail is its end.
func (c cutter) middle(head, tail []byte, size int64, limit int) cutting {
	whole := int64(len(head)) == size

	cut := c
	if whole {
		if text, used := front(head, limit); used == len(head) {
			var all cutting
			all.keep(text)
			return all
		}
		if text, used := cut.fromStart(head, limit, true); used == len(head) {
			return text
		}
	}

	half := max(0, limit-len(cut.mark(size))-1) / 2
	cut.line = min(maxLine, max(0, half-1))
	first, usedFirst := cut.fromStart(head, half, whole)
	if whole {
		tail = head[usedFirst:]
	}
	rest, usedRest := cut.fromEnd(tail, half, whole)

	left := size - int64(usedFirst) - int64(usedRest)
	first.omit(cut.mark(left)+"\n", left)
	first.join(rest)
	return first
}

// readEnds reads a small file whole into head, and of a large one the two
// ends. It may grow meanwhile, so its size is taken once.
func readEnds(path string) (head, tail []byte, size int64, err error) {
	f, err := os.Open(path) //nolint:gosec // the caller's own output file
	if err != nil {
		return nil, nil, 0, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, nil, 0, err
	}
	size = info.Size()
	if size <= 2*readSpan {
		head = make([]byte, size)
		_, err = f.ReadAt(head, 0)
		return head, nil, size, err
	}
	head, tail = make([]byte, readSpan), make([]byte, readSpan)
	if _, err = f.ReadAt(head, 0); err == nil {
		_, err = f.ReadAt(tail, size-readSpan)
	}
	return head, tail, size, err
}

func (c cutter) mark(left int64) string {
	return fmt.Sprintf(`[... %s bytes left out. All of it is in %q ...]`, grouped(left), c.shown)
}

// fromStart takes lines from the start of data while they fit, and says how
// many bytes of data they stand for. If data isn't whole its last line goes
// on elsewhere, and only its start is given: its end comes from the other
// side.
func (c cutter) fromStart(data []byte, limit int, whole bool) (out cutting, used int) {
	for used < len(data) {
		end := bytes.IndexByte(data[used:], '\n') + 1
		if end == 0 && !whole {
			start, n := front(data[used:], min(c.line/2, limit-len(out.text)-1))
			if n > 0 {
				out.keep(start)
				out.add("\n")
			}
			return out, used + n
		}
		if end == 0 {
			end = len(data) - used
		}
		line := c.shorten(data[used : used+end])
		if len(out.text)+len(line.text) > limit {
			break
		}
		out.join(line)
		used += end
	}
	return out, used
}

// fromEnd is fromStart from the other end.
func (c cutter) fromEnd(data []byte, limit int, whole bool) (out cutting, used int) {
	var lines []cutting
	size := 0
	for used < len(data) {
		rest := data[:len(data)-used]
		start := bytes.LastIndexByte(rest[:len(rest)-1], '\n') + 1
		if start == 0 && !whole {
			end, n := back(rest, min(c.line/2, limit-size))
			var line cutting
			line.keep(end)
			lines = append(lines, line)
			used += n
			break
		}
		line := c.shorten(rest[start:])
		if size+len(line.text) > limit {
			break
		}
		lines = append(lines, line)
		size += len(line.text)
		used += len(rest) - start
	}

	for _, line := range slices.Backward(lines) {
		out.join(line)
	}
	return out, used
}

// shorten makes a line readable and cuts it inside if it is too long.
func (c cutter) shorten(line []byte) (out cutting) {
	line, newline := bytes.CutSuffix(line, []byte("\n"))
	text, used := front(line, c.line)
	if used < len(line) {
		half := max(0, c.line-len(c.mark(int64(len(line))))) / 2
		first, n := front(line, half)
		last, m := back(line, half)
		left := int64(len(line) - n - m)
		out.keep(first)
		out.omit(c.mark(left), left)
		text = last
	}
	if newline {
		text += "\n"
	}
	out.keep(text)
	return out
}

// front is as much of the start of data as fits in limit bytes, with bad
// UTF-8 and NULs replaced, and how many bytes of data that is.
func front(data []byte, limit int) (text string, used int) {
	var out strings.Builder
	for used < len(data) {
		r, n := utf8.DecodeRune(data[used:])
		if r == 0 {
			r = utf8.RuneError
		}
		if out.Len()+utf8.RuneLen(r) > limit {
			break
		}
		out.WriteRune(r)
		used += n
	}
	return out.String(), used
}

// back is front from the other end.
func back(data []byte, limit int) (text string, used int) {
	size := 0
	for used < len(data) {
		r, n := utf8.DecodeLastRune(data[:len(data)-used])
		if r == 0 {
			r = utf8.RuneError
		}
		if size+utf8.RuneLen(r) > limit {
			break
		}
		size += utf8.RuneLen(r)
		used += n
	}
	text, _ = front(data[len(data)-used:], size)
	return text, used
}

// grouped writes 1204332 as 1,204,332.
func grouped(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
