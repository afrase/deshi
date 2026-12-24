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
	began := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	at := func(pid, session int, start time.Time) process {
		return process{pid: pid, group: session, session: session, start: start, live: true}
	}
	dead := at(100, 100, began)
	dead.live = false
	child := at(101, 100, began.Add(time.Minute))
	other := at(102, 100, began.Add(time.Minute))
	tests := []struct {
		name   string
		all    []process
		marked int
		want   int
	}{
		{"shell and child", []process{at(100, 100, began), child, at(7, 7, began)}, 0, 2},
		{"start read a little differently", []process{at(100, 100, began.Add(time.Second))}, 0, 1},
		{"number reused", []process{at(100, 100, began.Add(3*time.Second)), child}, 101, 0},
		{"shell gone", []process{child, other}, 102, 2},
		{"shell a zombie", []process{dead, child}, 101, 1},
		{"shell gone, nothing proves it", []process{child, other}, 0, 0},
		{"shell gone, the mark in another session", []process{child, at(7, 7, began)}, 7, 0},
		{"nothing left", []process{at(7, 7, began)}, 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := leftover(tt.all, 100, began, func(pid int) bool { return pid == tt.marked }); len(got) != tt.want {
				t.Errorf("found %+v, want %d", got, tt.want)
			}
		})
	}
}

// mark is in the environment of every command testSpec starts.
const mark = "BAKERY=open"

// serveEnv makes TestCrashHelper a server that a command leaves running.
const serveEnv = "DESHI_TEST_SERVE"

// crashEnv makes TestCrashHelper the program that crashes.
const crashEnv = "DESHI_TEST_CRASH"

func TestCrashHelper(t *testing.T) {
	if os.Getenv(serveEnv) != "" {
		time.Sleep(time.Minute) // it gives up, should a test fail to end it
		return
	}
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
	// Not a sleep: macOS doesn't tell the environment of its own programs.
	serve := serveEnv + "=1 '" + os.Args[0] + "' -test.run='^TestCrashHelper$' &"
	for name, command := range map[string]string{
		"shell alive": "trap '' TERM; sleep 1000 & echo ready; wait; sleep 1000",
		"shell gone":  serve + " sleep 1000 & echo ready",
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
			t.Cleanup(func() { _, _ = StopLeftover(pid, started, mark) })

			// Whatever isn't surely that command is left alone.
			if _, err := StopLeftover(pid, started.Add(time.Hour), "BAKERY=closed"); err != nil {
				t.Fatal(err)
			}
			if left, err := look(func() ([]process, error) { return session(pid) }); err != nil || len(left) == 0 {
				t.Fatalf("stopped with the wrong start time and mark: %+v, %v", left, err)
			}

			if stuck, err := StopLeftover(pid, started, mark); err != nil || len(stuck) > 0 {
				t.Errorf("stuck %v, %v", stuck, err)
			}
			if left, err := look(func() ([]process, error) { return session(pid) }); err != nil || len(left) > 0 {
				t.Errorf("left %+v, %v", left, err)
			}
		})
	}
}
