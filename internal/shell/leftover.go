package shell

import (
	"slices"
	"time"
)

// slack is how far apart two readings of one start time may be: a log may
// keep it in milliseconds, and on Linux it moves when the clock is set. No
// process id comes round again in this time.
const slack = 2 * time.Second

// StopLeftover stops what a command left when the program that ran it
// crashed. pid and started are the Command's own, and mark is a NAME=value
// of its Spec.Env that no other command has. Anything that isn't surely the
// same command is left alone. The caller must know that the program is gone.
// It returns the processes that could not be ended.
func StopLeftover(pid int, started time.Time, mark string) ([]int, error) {
	// Who was proven once stays so: the last one with the mark may end
	// first, and Linux shows no environment while a program is starting.
	var proven []process
	marked := func(p process) bool {
		same := func(q process) bool { return q.pid == p.pid && q.start.Equal(p.start) }
		return slices.ContainsFunc(proven, same) || slices.Contains(environOf(p.pid), mark)
	}
	find := func() ([]process, error) {
		all, err := readProcesses()
		if err != nil {
			return nil, err
		}
		members := leftover(all, pid, started, marked)
		if len(members) > 0 {
			proven = members
		}
		return members, nil
	}
	if _, err := find(); err != nil {
		return nil, err
	}
	// Asked again before each signal, so a number that goes to another
	// program meanwhile is noticed.
	return pidsOf(end(find)), nil
}

// leftover are the live members of the session that the command began, or
// none if the session may be another one by now.
func leftover(all []process, pid int, started time.Time, marked func(process) bool) []process {
	members := membersOf(all, pid)
	for _, p := range members {
		if p.pid == pid {
			if p.start.Sub(started).Abs() > slack {
				return nil // the number was given to another program
			}
			return members
		}
	}

	// Without the shell the number proves nothing: it may have been another
	// session's since. One member with the command's mark does. macOS hides
	// the environment of its own programs, so a sleep left alone stays.
	if slices.ContainsFunc(members, marked) {
		return members
	}
	return nil
}
