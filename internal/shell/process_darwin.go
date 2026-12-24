package shell

import (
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

func bootTime() (time.Time, error) {
	tv, err := unix.SysctlTimeval("kern.boottime")
	if err != nil {
		return time.Time{}, err
	}
	return time.Unix(tv.Unix()), nil
}
