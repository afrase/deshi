package shell

import (
	"bytes"
	"encoding/binary"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const zombie = 5 // SZOMB in sys/proc.h

func readProcess(pid int) (process, bool) {
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return process{}, false
	}
	return processOf(k), true
}

func readProcesses() ([]process, error) {
	table, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}
	all := make([]process, 0, len(table))
	for i := range table {
		all = append(all, processOf(&table[i]))
	}
	return all, nil
}

func processOf(k *unix.KinfoProc) process {
	pid := int(k.Proc.P_pid)
	group := int(k.Eproc.Pgid)
	// The table leaves the session out. One that has ended since can't tell
	// it any more, but may have started another in its group: for this look
	// it still lives.
	session, err := unix.Getsid(pid)
	if err != nil {
		session = group
	}
	return process{
		pid:     pid,
		group:   group,
		session: session,
		start:   time.Unix(k.Proc.P_starttime.Unix()),
		live:    k.Proc.P_stat != zombie,
	}
}

// environOf is the environment a process was started with, nil when the
// system doesn't tell it. The kernel gives a count of arguments, the
// program's path, padding, the arguments and then the environment.
func environOf(pid int) []string {
	raw, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil || len(raw) < 4 {
		return nil
	}
	count := int(binary.NativeEndian.Uint32(raw))
	_, rest, _ := bytes.Cut(raw[4:], []byte{0})
	words := strings.Split(string(bytes.TrimLeft(rest, "\x00")), "\x00")
	if count > len(words) {
		return nil
	}
	return words[count:]
}
