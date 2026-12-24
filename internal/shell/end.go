package shell

import (
	"time"

	"golang.org/x/sys/unix"
)

// How long a polite signal has to work, and then how long a kill has.
// Changed by tests only.
var grace = 2 * time.Second

// signal is changed by a test that needs a process it may not signal.
var signal = unix.Kill

// end stops the processes that find returns: a polite signal to each group,
// and after the grace time a kill, again and again, since a program that
// keeps forking can slip past one. It returns what still lives after that.
//
// What a signal reported means nothing here: EPERM is "only zombies left"
// on macOS and "not yours" elsewhere. Only the table says who is left.
func end(find func() ([]process, error)) []process {
	var asked, killed time.Time
	for start := time.Now(); ; time.Sleep(20 * time.Millisecond) {
		began := time.Now()
		left, err := look(find)
		if err == nil && len(left) == 0 {
			return nil
		}
		switch {
		case asked.IsZero():
			// A look that failed may miss who is to be asked.
			if err == nil || began.Sub(start) > grace {
				signalAll(left, unix.SIGTERM)
				asked = time.Now()
			}
		case killed.IsZero() && time.Since(asked) < grace: // it may still end by itself
		// Only a look begun after that time says who outlived the kill: on
		// a slow computer one look can take longer than a second.
		case !killed.IsZero() && began.Sub(killed) > grace:
			return left
		default:
			signalAll(left, unix.SIGKILL)
			if killed.IsZero() {
				killed = time.Now()
			}
		}
	}
}

func signalAll(members []process, s unix.Signal) {
	for _, group := range groupsOf(members) {
		_ = signal(-group, s)
	}
}
