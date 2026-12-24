package shell

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestLeftover(t *testing.T) {
	boot := time.Date(2026, 5, 1, 8, 0, 0, 0, time.UTC)
	began := boot.Add(time.Hour)
	at := func(pid, session int, start time.Time) process {
		return process{pid: pid, group: session, session: session, start: start, live: true}
	}
	dead := at(100, 100, began)
	dead.live = false
	tests := []struct {
		name string
		all  []process
		boot time.Time
		want int
	}{
		{"shell and child", []process{at(100, 100, began), at(101, 100, began.Add(time.Minute)), at(7, 7, boot)}, boot, 2},
		{"start read a little differently", []process{at(100, 100, began.Add(time.Second))}, boot, 1},
		{"number reused", []process{at(100, 100, began.Add(3*time.Second)), at(101, 100, began.Add(time.Minute))}, boot, 0},
		{"shell gone", []process{at(101, 100, began.Add(time.Minute))}, boot, 1},
		{"shell a zombie", []process{dead, at(101, 100, began.Add(time.Minute))}, boot, 1},
		{"shell gone, restarted since", []process{at(101, 100, began.Add(3*time.Hour))}, began.Add(2 * time.Hour), 0},
		{"shell gone, one is older", []process{at(101, 100, began.Add(-time.Minute)), at(102, 100, began.Add(time.Minute))}, boot, 0},
		{"nothing left", []process{at(7, 7, boot)}, boot, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := leftover(tt.all, 100, began, tt.boot); len(got) != tt.want {
				t.Errorf("found %+v, want %d", got, tt.want)
			}
		})
	}
}

// crashEnv makes TestCrashHelper the program that crashes.
const crashEnv = "DESHI_TEST_CRASH"

func TestCrashHelper(t *testing.T) {
	command := os.Getenv(crashEnv)
	if command == "" {
		t.Skip("run by TestStopLeftover")
	}
	c, out := start(t, command)
	out.waitReady(t)
	_, _ = fmt.Fprintln(os.Stdout, c.PID, c.Started.UnixMilli())
	select {}
}

func TestStopLeftover(t *testing.T) {
	setVar(t, &grace, 500*time.Millisecond)
	for name, command := range map[string]string{
		"shell alive": "trap '' TERM; sleep 1000 & echo ready; wait; sleep 1000",
		"shell gone":  "sleep 1000 & echo ready",
		"forking":     forking + " echo ready",
	} {
		t.Run(name, func(t *testing.T) {
			helper := exec.Command(os.Args[0], "-test.run=^TestCrashHelper$", "-test.v")
			helper.Env = append(os.Environ(), crashEnv+"="+command, "TMPDIR="+t.TempDir())
			stdout, err := helper.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := helper.Start(); err != nil {
				t.Fatal(err)
			}
			var pid int
			var milli int64
			for lines := bufio.NewScanner(stdout); lines.Scan(); {
				if n, _ := fmt.Sscan(lines.Text(), &pid, &milli); n == 2 {
					break
				}
			}
			_ = helper.Process.Kill()
			_ = helper.Wait()
			if milli == 0 {
				t.Fatal("the helper started nothing")
			}
			started := time.UnixMilli(milli)
			t.Cleanup(func() { _, _ = StopLeftover(pid, started) })

			// Whatever isn't surely that command is left alone.
			if _, err := StopLeftover(pid, started.Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			if left, err := look(func() ([]process, error) { return session(pid) }); err != nil || len(left) == 0 {
				t.Fatalf("stopped with the wrong start time: %+v, %v", left, err)
			}

			if stuck, err := StopLeftover(pid, started); err != nil || len(stuck) > 0 {
				t.Errorf("stuck %v, %v", stuck, err)
			}
			if left, err := look(func() ([]process, error) { return session(pid) }); err != nil || len(left) > 0 {
				t.Errorf("left %+v, %v", left, err)
			}
		})
	}
}
