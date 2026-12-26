package log

// From sys/fcntl.h. x/sys/unix omits these on Darwin.
const (
	setLock     = 90 // F_OFD_SETLK
	waitLock    = 91 // F_OFD_SETLKW
	inspectLock = 92 // F_OFD_GETLK
)
