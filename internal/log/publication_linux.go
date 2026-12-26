package log

import "golang.org/x/sys/unix"

const (
	setLock     = unix.F_OFD_SETLK
	inspectLock = unix.F_OFD_GETLK
)
