package shell

import (
	"unsafe"

	"golang.org/x/sys/unix"
)

const onlyPID = 1 // P_PID in sys/wait.h

// childInfo is the start of siginfo_t, with room for the rest.
type childInfo struct {
	_      [2]int32 // signal, errno
	code   int32
	_      [2]int32 // pid, uid
	status int32
	_      [128]byte
}

// peek is waitid(2) without reaping.
func peek(pid int, info *childInfo) error {
	_, _, errno := unix.Syscall6(unix.SYS_WAITID, onlyPID, uintptr(pid), //nolint:staticcheck // x/sys has no wrapper for it here
		uintptr(unsafe.Pointer(info)), unix.WEXITED|unix.WNOWAIT, 0, 0) //nolint:gosec // the call fills a plain struct
	if errno != 0 {
		return errno
	}
	return nil
}
