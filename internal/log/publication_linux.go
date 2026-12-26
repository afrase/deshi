package log

import "golang.org/x/sys/unix"

const (
	setLock     = unix.F_OFD_SETLK
	waitLock    = unix.F_OFD_SETLKW
	inspectLock = unix.F_OFD_GETLK
)
