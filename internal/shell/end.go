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
	polite := time.Now().Add(grace)
	last := polite.Add(grace)
	asked := false
	for {
		left, err := look(find)
		if err == nil && len(left) == 0 {
			return nil
		}
		now := time.Now()
		if now.After(last) {
			return left
		}
		switch {
		case now.After(polite):
			signalAll(left, unix.SIGKILL)
		case !asked && err == nil:
			signalAll(left, unix.SIGTERM)
			asked = true
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func signalAll(members []process, s unix.Signal) {
	for _, group := range groupsOf(members) {
		_ = signal(-group, s)
	}
}
