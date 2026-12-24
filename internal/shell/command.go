package shell

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

// How long to wait for a command when the model doesn't say, and at most.
const (
	DefaultWait = 120 * time.Second
	MaxWait     = time.Hour
)

const (
	livePeriod = 150 * time.Millisecond // between two looks at the output
	livePiece  = 16 << 10               // the most of it given at a time
)

// Changed by tests only.
var (
	maxOutput int64   = 1 << 30
	minFree   float64 = 16 << 20               // with less than this the disk counts as full
	settle            = 100 * time.Millisecond // for helpers that end just after the shell
)

// How says how a command stands.
type How string

// The three ways.
const (
	Ended   How = "ended"   // by itself, or by a signal that isn't ours
	Running How = "running" // still going, in the background now
	Stopped How = "stopped" // by Stop, or by a limit: then Reason says which
)

// Result is how a command stood when Wait returned.
type Result struct {
	How    How
	Exit   int // as bash counts it: 128 and the signal's number after a signal
	Signal int // what ended it; 0 for none
	Took   time.Duration
	Bytes  int64  // the size of the output file
	Reason string // why a limit stopped it
	Groups []int  // process groups that still run
	Stuck  []int  // processes that a stop could not end
}

// Command is a command that was started.
type Command struct {
	PID     int       // also its process group and session
	Started time.Time // by the system's process table; with PID it names the process for StopLeftover

	spec  Spec
	began time.Time
	done  chan struct{}
	gone  chan struct{}
	stops chan chan []int

	result Result // set once, before done is closed

	// The rest belongs to the command's goroutine.
	cmd    *exec.Cmd
	out    *os.File
	exited chan status
	status *status // nil until the shell has ended
	told   int64   // how far Live has the output
	seen   process // a member of the session that lived at the last look
}

// status is how the shell ended.
type status struct {
	exit, signal int
	at           time.Time
}

func watch(spec Spec, cmd *exec.Cmd, out *os.File, self process, began time.Time) *Command {
	c := &Command{
		PID:     self.pid,
		Started: self.start,
		spec:    spec,
		began:   began,
		done:    make(chan struct{}),
		gone:    make(chan struct{}),
		stops:   make(chan chan []int),
		cmd:     cmd,
		out:     out,
		exited:  make(chan status, 1),
		seen:    self,
	}
	go func() {
		st := status{exit: -1}
		defer func() {
			_ = recover() // the exit code stays unknown, that is all
			st.at = time.Now()
			c.exited <- st
		}()
		st.exit, st.signal = waitExit(c.PID)
	}()
	go c.run()

	return c
}

// Done is closed when the command has ended or a stop is over.
func (c *Command) Done() <-chan struct{} { return c.done }

// Gone is closed after Done, when nothing that the command started in its
// session is left either.
func (c *Command) Gone() <-chan struct{} { return c.gone }

// Wait returns when the command has ended, limit (at most MaxWait) is over
// or ctx is done. In the last two cases the command goes on in the
// background and the result says Running. After Done it returns at once.
func (c *Command) Wait(ctx context.Context, limit time.Duration) Result {
	timer := time.NewTimer(min(limit, MaxWait))
	defer timer.Stop()

	select {
	case <-c.done:
	case <-timer.C:
	case <-ctx.Done():
	}
	select {
	case <-c.done:
		return c.result
	default:
	}

	took := time.Since(c.began)
	groups := []int{c.PID}
	if members, err := session(c.PID); err == nil && len(members) > 0 {
		groups = groupsOf(members)
	}
	return Result{How: Running, Took: took, Bytes: c.size(), Groups: groups}
}

// Stop ends the command and all in its session, and what it left behind if
// it has ended already. It takes at most twice the grace time and returns
// the processes that could not be ended. It may be called again.
func (c *Command) Stop() []int {
	answer := make(chan []int, 1)
	select {
	case c.stops <- answer:
	case <-c.gone:
		return nil
	}
	select {
	case stuck := <-answer:
		return stuck
	case <-c.gone:
		return nil
	}
}

// run looks after the command until nothing of it is left. The shell is
// observed but not reaped until then: a zombie keeps its process id taken,
// so the group and session of that number stay ours to signal.
func (c *Command) run() {
	defer func() {
		if p := recover(); p != nil {
			c.spec.Live = nil
			c.stop(fmt.Sprintf("an internal error: %v", p))
		}
		if c.status != nil {
			_ = c.cmd.Wait()
		}
		_ = c.out.Close()
		close(c.gone)
	}()
	tick := time.NewTicker(livePeriod)
	defer tick.Stop()

	for c.status == nil || c.alive() {
		select {
		case st := <-c.exited:
			c.ended(st)
		case answer := <-c.stops:
			select {
			case st := <-c.exited:
				c.ended(st)
			default:
			}
			answer <- c.stop("")
		case <-tick.C:
			c.tell()
			c.check()
		}
	}
}

// ended takes in the end of the shell.
func (c *Command) ended(st status) {
	c.status = &st
	c.check()

	// Something like >(tee log) ends a moment after the shell, and is not
	// worth a word.
	members, _ := look(c.members)
	for until := time.Now().Add(settle); len(members) > 0 && time.Now().Before(until); {
		time.Sleep(settle / 10)
		members, _ = look(c.members)
	}
	c.tell()
	c.finish(Result{How: Ended, Took: st.at.Sub(c.began), Groups: groupsOf(members)})
}

// stop ends all that is left. reason is "" when the caller asked for it.
func (c *Command) stop(reason string) []int {
	took := time.Since(c.began)
	stuck := pidsOf(end(c.members))
	if c.status == nil && !slices.Contains(stuck, c.PID) {
		st := <-c.exited
		c.status = &st
	}
	if c.size() > maxOutput {
		_ = c.out.Truncate(maxOutput)
	}
	c.tell()
	c.finish(Result{How: Stopped, Took: took, Reason: reason, Stuck: stuck})

	// Whoever asked meanwhile gets the same answer, not a stop of their own.
	for {
		select {
		case answer := <-c.stops:
			answer <- stuck
		default:
			return stuck
		}
	}
}

func (c *Command) finish(r Result) {
	select {
	case <-c.done:
		return // what it left behind was stopped, its result stands
	default:
	}
	if c.status != nil {
		r.Exit, r.Signal = c.status.exit, c.status.signal
	}
	r.Bytes = c.size()
	c.result = r
	close(c.done)
}

// check stops the command at the limits it cannot be trusted to keep.
func (c *Command) check() {
	if c.size() > maxOutput {
		c.stop(fmt.Sprintf("its output passed %d MiB", maxOutput>>20))
		return
	}
	var fs unix.Statfs_t
	if err := unix.Fstatfs(int(c.out.Fd()), &fs); err != nil {
		return
	}
	// A file system without a size reports no blocks at all.
	if fs.Blocks > 0 && float64(fs.Bavail)*float64(fs.Bsize) < minFree {
		c.stop("the disk is full")
	}
}

// members are the live processes of the command.
func (c *Command) members() ([]process, error) {
	members, err := session(c.PID)
	if err != nil && c.status == nil {
		// The shell itself is still there, and its group with it.
		return []process{{pid: c.PID, group: c.PID, session: c.PID, live: true}}, nil
	}
	return members, err
}

// alive says if any member lives. It asks for one it knows first, since it
// is called often and reading the whole table costs more.
func (c *Command) alive() bool {
	if p, ok := readProcess(c.seen.pid); ok && p.live && p.session == c.PID {
		return true
	}
	members, err := look(c.members)
	if err != nil {
		return true // unknown: look again
	}
	if len(members) == 0 {
		return false
	}
	c.seen = members[0]
	return true
}

func (c *Command) size() int64 {
	info, err := c.out.Stat() // not by name: the command may have removed it
	if err != nil {
		return 0
	}
	return info.Size()
}

// tell gives Live what is new, cut between characters.
func (c *Command) tell() {
	size := c.size()
	if c.spec.Live == nil || size <= c.told {
		return
	}
	from := max(c.told, size-livePiece)
	data := make([]byte, size-from)
	n, _ := c.out.ReadAt(data, from) // what could not be read comes next time
	data = data[:n]
	if from > c.told {
		for skipped := 0; skipped < utf8.UTFMax-1 && len(data) > 0 && !utf8.RuneStart(data[0]); skipped++ {
			data = data[1:]
			from++
		}
	}
	data = data[:whole(data)]
	if len(data) == 0 {
		return
	}
	c.told = from + int64(len(data))
	c.spec.Live(Piece{Offset: from, Data: data})
}

// whole is how much of data is left without a character cut off at its end.
func whole(data []byte) int {
	for i := len(data) - 1; i >= 0 && i >= len(data)-utf8.UTFMax; i-- {
		if utf8.RuneStart(data[i]) {
			if !utf8.FullRune(data[i:]) {
				return i
			}
			break
		}
	}
	return len(data)
}
