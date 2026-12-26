package shell

import (
	"bytes"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The kernel tells times to programs in these ticks, whatever its own.
const tick = time.Second / 100

func readProcess(pid int) (process, bool) {
	boot, err := bootTime()
	if err != nil {
		return process{}, false
	}
	return readStat(pid, boot)
}

func readProcesses() ([]process, error) {
	boot, err := bootTime()
	if err != nil {
		return nil, err
	}
	proc, err := os.Open("/proc")
	if err != nil {
		return nil, err
	}
	defer func() { _ = proc.Close() }()
	names, err := proc.Readdirnames(-1)
	if err != nil {
		return nil, err
	}

	// The newest first: one that forks and ends before it is read hides its
	// child, and a chain of those is always at the end.
	var all []process
	for _, name := range slices.Backward(names) {
		pid, err := strconv.Atoi(name)
		if err != nil {
			continue
		}
		// One that can't be read has just ended.
		if p, ok := readStat(pid, boot); ok {
			all = append(all, p)
		}
	}
	return all, nil
}

func readStat(pid int, boot time.Time) (process, bool) {
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat") //nolint:gosec // the path is made of a number
	if err != nil {
		return process{}, false
	}
	return parseStat(pid, stat, boot)
}

// environOf is the environment a process was started with, nil when the
// system doesn't tell it.
func environOf(pid int) []string {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
	if err != nil {
		return nil
	}
	return strings.Split(string(raw), "\x00")
}

// parseStat reads the fields after the name, which stands in brackets and
// may hold anything, brackets too.
func parseStat(pid int, stat []byte, boot time.Time) (process, bool) {
	fields := bytes.Fields(stat[bytes.LastIndexByte(stat, ')')+1:])
	if len(fields) < 20 {
		return process{}, false
	}
	number := func(i int) int {
		n, _ := strconv.Atoi(string(fields[i])) // the kernel writes numbers here
		return n
	}
	// A process whose first thread has ended reads as a zombie while its
	// other threads run on.
	state, threads := fields[0][0], number(17)
	dead := state == 'X' || state == 'x' || (state == 'Z' && threads <= 1)

	return process{
		pid:     pid,
		group:   number(2),
		session: number(3),
		start:   boot.Add(time.Duration(number(19)) * tick),
		live:    !dead,
	}, true
}

// bootTime is a whole second, and moves when the clock is set.
func bootTime() (time.Time, error) {
	stat, err := os.ReadFile("/proc/stat")
	if err != nil {
		return time.Time{}, err
	}
	for line := range strings.Lines(string(stat)) {
		if after, ok := strings.CutPrefix(line, "btime "); ok {
			seconds, err := strconv.ParseInt(strings.TrimSpace(after), 10, 64)
			return time.Unix(seconds, 0), err
		}
	}
	return time.Time{}, errors.New("/proc/stat doesn't say when the computer started")
}
