package shell

import (
	"errors"
	"time"

	"golang.org/x/sys/unix"
)

// What childInfo.code says of a child that has ended, the same on both
// systems.
const (
	childExited = 1
	childKilled = 2
	childDumped = 3
)

// waitExit blocks until the child has ended and says how, but leaves it a
// zombie. An exit code of -1 is unknown: someone else has reaped it.
func waitExit(pid int) (exit, signal int) {
	for {
		var info childInfo
		err := peek(pid, &info)
		switch {
		case errors.Is(err, unix.EINTR):
			continue
		case err != nil:
			return -1, 0
		}
		switch info.code {
		case childExited:
			return int(info.status) & 0xff, 0 // macOS gives all bits of a negative one
		case childKilled, childDumped:
			return 128 + int(info.status), int(info.status)
		}
		// macOS also returns for a child that is only suspended, each time.
		time.Sleep(livePeriod)
	}
}
