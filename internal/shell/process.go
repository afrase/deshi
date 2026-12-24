package shell

import (
	"slices"
	"time"
)

// process is one line of the system's process table.
type process struct {
	pid, group, session int
	start               time.Time
	live                bool // not a zombie
}

// session are the live processes of a session. A command's session holds
// its group, and also the groups that job control or timeout(1) make in it.
func session(id int) ([]process, error) {
	all, err := readProcesses()
	return membersOf(all, id), err
}

func membersOf(all []process, session int) []process {
	var members []process
	for _, p := range all {
		if p.live && p.session == session {
			members = append(members, p)
		}
	}
	return members
}

func groupsOf(members []process) []int {
	var groups []int
	for _, p := range members {
		groups = append(groups, p.group)
	}
	slices.Sort(groups)
	return slices.Compact(groups)
}

func pidsOf(members []process) []int {
	var pids []int
	for _, p := range members {
		pids = append(pids, p.pid)
	}
	return pids
}

func contains(members []process, pid int) bool {
	return slices.Contains(pidsOf(members), pid)
}
