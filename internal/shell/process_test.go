package shell

import (
	"slices"
	"testing"
	"time"
)

func TestProcessTable(t *testing.T) {
	before := time.Now()
	c, _ := start(t, "sleep 1000")
	boot, err := bootTime()
	if err != nil || !boot.Before(before) {
		t.Fatalf("boot %v, %v", boot, err)
	}
	if off := c.Started.Sub(before).Abs(); off > 2*time.Second {
		t.Errorf("start time is off by %v", off)
	}
	all, err := readProcesses()
	if err != nil {
		t.Fatal(err)
	}
	members := membersOf(all, c.PID)
	if len(members) == 0 || !slices.Contains(pidsOf(members), c.PID) || !members[0].start.Equal(c.Started) || members[0].group != c.PID {
		t.Errorf("table has %+v", members)
	}
	if slices.Contains(pidsOf(all), 1) != isThere(1) {
		t.Error("process 1 is missing")
	}
}

func isThere(pid int) bool {
	_, ok := readProcess(pid)
	return ok
}
