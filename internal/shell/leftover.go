package shell

import "time"

// slack is how far apart two readings of one start time may be: a log may
// keep it in milliseconds, and on Linux it moves when the clock is set. No
// process id comes round again in this time.
const slack = 2 * time.Second

// StopLeftover stops what a command left when the program that ran it
// crashed. pid and started are the Command's own; anything that isn't surely
// the same command is left alone. The caller must know that the program is
// gone. It returns the processes that could not be ended.
func StopLeftover(pid int, started time.Time) ([]int, error) {
	find := func() ([]process, error) {
		all, err := readProcesses()
		if err != nil {
			return nil, err
		}
		boot, err := bootTime()
		if err != nil {
			return nil, err
		}
		return leftover(all, pid, started, boot), nil
	}
	if _, err := find(); err != nil {
		return nil, err
	}
	// Asked again before each signal, so a number that goes to another
	// program meanwhile is noticed.
	return pidsOf(end(find)), nil
}

// leftover are the live members of the session that the command began, or
// none if the session is another one by now.
func leftover(all []process, pid int, started, boot time.Time) []process {
	members := membersOf(all, pid)
	for _, p := range members {
		if p.pid == pid {
			if p.start.Sub(started).Abs() > slack {
				return nil // the number was given to another program
			}
			return members
		}
	}

	// Without the shell the number alone proves little.
	if boot.After(started) {
		return nil
	}
	for _, p := range members {
		if p.start.Before(started.Add(-slack)) {
			return nil
		}
	}
	return members
}
