package shell

import (
	"unsafe"

	"golang.org/x/sys/unix"
)

// childInfo is siginfo_t as it is for a child, with room for the rest.
type childInfo struct {
	_      [2]int32 // signal, errno
	code   int32
	_      [0]uintptr // what follows is aligned like a pointer
	_      [2]int32   // pid, uid
	status int32
	_      [128]byte
}

// peek is waitid(2) without reaping.
func peek(pid int, info *childInfo) error {
	return unix.Waitid(unix.P_PID, pid, (*unix.Siginfo)(unsafe.Pointer(info)), //nolint:gosec // childInfo is larger, and laid out the same
		unix.WEXITED|unix.WNOWAIT, nil)
}
