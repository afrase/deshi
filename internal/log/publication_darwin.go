package log

// From sys/fcntl.h. x/sys/unix omits these on Darwin.
const (
	setLock     = 90 // F_OFD_SETLK
	inspectLock = 92 // F_OFD_GETLK
)
