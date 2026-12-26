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
// middle if it is long, and a last line that says how the command stands. It
// has at most limit bytes, and never more than MaxText. shown is the file as
// the model is told of it.
func Text(path, shown, last string, limit int) string {
	limit = min(limit, MaxText) - len(last) - 1 // and a newline
	output, err := cutFile(path, shown, limit)
	if err != nil {
		output = "[its output can't be read: " + plain(err) + "]"
	}
	if output != "" && !strings.HasSuffix(output, "\n") {
		output += "\n"
	}
	return output + last
}

// LastLine says how the command stands.
func (c *Command) LastLine(r Result) string {
	switch r.How {
	case Running:
		return fmt.Sprintf(`[still running after %.0f s, process %d. Output goes to %q. You get a note when it ends. To stop it: %s]`,
			r.Took.Seconds(), c.PID, c.spec.Shown, killLine(r.Groups))
	case Stopped:
		return stoppedLine(r)
	case Ended:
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
		line += ". Not all of its output was kept: " + r.Reason
	}
	if len(r.Groups) > 0 {
		line += ". It left processes running. To stop them: " + killLine(r.Groups)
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

func killLine(groups []int) string {
	var line strings.Builder
	line.WriteString("kill --")
	for _, group := range groups {
		fmt.Fprintf(&line, " -%d", group)
	}
	return line.String()
}

// cutter cuts output to a size and says where the whole of it is.
type cutter struct {
	shown string
	line  int // the most bytes of one line
}

// Cut gives a text as it is or, if it has more than limit bytes, its start and
// its end with a line between them that says that all of it is in shown.
func Cut(text, shown string, limit int) string {
	return cutter{shown: shown, line: limit}.middle([]byte(text), nil, int64(len(text)), limit)
}

// cutFile is Cut for a file. If it has more than limit bytes its long lines are cut
// first, which may be enough.
func cutFile(path, shown string, limit int) (string, error) {
	head, tail, size, err := readEnds(path)
	if err != nil {
		return "", err
	}
	return cutter{shown: shown, line: maxLine}.middle(head, tail, size, limit), nil
}

// middle cuts what has size bytes. head is all of it, or tail is its end.
func (c cutter) middle(head, tail []byte, size int64, limit int) string {
	whole := int64(len(head)) == size

	cut := c
	if whole {
		if text, used := front(head, limit); used == len(head) {
			return text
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

	return first + cut.mark(size-int64(usedFirst)-int64(usedRest)) + "\n" + rest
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
func (c cutter) fromStart(data []byte, limit int, whole bool) (text string, used int) {
	var out strings.Builder
	for used < len(data) {
		end := bytes.IndexByte(data[used:], '\n') + 1
		if end == 0 && !whole {
			start, n := front(data[used:], min(c.line/2, limit-out.Len()-1))
			if n > 0 {
				out.WriteString(start + "\n")
			}
			return out.String(), used + n
		}
		if end == 0 {
			end = len(data) - used
		}
		line := c.shorten(data[used : used+end])
		if out.Len()+len(line) > limit {
			break
		}
		out.WriteString(line)
		used += end
	}
	return out.String(), used
}

// fromEnd is fromStart from the other end.
func (c cutter) fromEnd(data []byte, limit int, whole bool) (text string, used int) {
	var lines []string
	size := 0
	for used < len(data) {
		rest := data[:len(data)-used]
		start := bytes.LastIndexByte(rest[:len(rest)-1], '\n') + 1
		if start == 0 && !whole {
			line, n := back(rest, min(c.line/2, limit-size))
			lines = append(lines, line)
			used += n
			break
		}
		line := c.shorten(rest[start:])
		if size+len(line) > limit {
			break
		}
		lines = append(lines, line)
		size += len(line)
		used += len(rest) - start
	}

	var out strings.Builder
	for _, line := range slices.Backward(lines) {
		out.WriteString(line)
	}
	return out.String(), used
}

// shorten makes a line readable and cuts it inside if it is too long.
func (c cutter) shorten(line []byte) string {
	line, newline := bytes.CutSuffix(line, []byte("\n"))
	text, used := front(line, c.line)
	if used < len(line) {
		half := max(0, c.line-len(c.mark(int64(len(line))))) / 2
		first, n := front(line, half)
		last, m := back(line, half)
		text = first + c.mark(int64(len(line)-n-m)) + last
	}
	if newline {
		text += "\n"
	}
	return text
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
