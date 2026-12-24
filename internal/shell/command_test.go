package shell

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

// forking leaves a chain of processes behind that take no polite signal.
// Each ends as soon as it has started the next one. It gives up after a
// minute, should a test fail to end it.
const forking = `perl -e '$SIG{TERM} = "IGNORE"; while (time - $^T < 60) { exit if fork }' &`

func TestHandOver(t *testing.T) {
	dir := t.TempDir()
	stop := filepath.Join(dir, "stop")
	c, out := start(t, "echo ready; until [ -e "+stop+" ]; do sleep 0.02; done; echo bye; exit 3")
	out.waitReady(t)

	r := c.Wait(context.Background(), time.Millisecond)
	if r.How != Running || len(r.Groups) != 1 || r.Groups[0] != c.PID {
		t.Fatalf("after the limit: %+v", r)
	}
	// Told to come back early.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if r := c.Wait(ctx, time.Hour); r.How != Running {
		t.Fatalf("after a cancel: %+v", r)
	}
	if isClosed(c.Done()) {
		t.Fatal("the hand-over ended the command")
	}

	if err := os.WriteFile(stop, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r, text := c.wait(t)
	if r.How != Ended || r.Exit != 3 || text != "ready\nbye\n" {
		t.Errorf("at its end: %+v, output %q", r, text)
	}
	waitClosed(t, c.Gone())
}

func TestWaitLimit(t *testing.T) {
	for limit, want := range map[time.Duration]time.Duration{
		-time.Second:    0,
		0:               0,
		5 * time.Second: 5 * time.Second,
		2 * time.Hour:   MaxWait,
	} {
		synctest.Test(t, func(t *testing.T) {
			began := time.Now()
			c := &Command{PID: os.Getpid(), began: began, done: make(chan struct{})}
			r := c.Wait(t.Context(), limit)
			if took := time.Since(began); r.How != Running || took != want {
				t.Errorf("a limit of %v: waited %v, %+v", limit, took, r)
			}
		})
	}
}

func TestLeftBehind(t *testing.T) {
	for _, command := range []string{
		"sleep 1000 & echo ready",
		"nohup sleep 1000 >/dev/null 2>&1 & echo ready",
		// Job control and timeout(1) make a group of their own.
		"set -m; sleep 1000 & echo ready",
	} {
		t.Run(command, func(t *testing.T) {
			c, _ := start(t, command)
			r, _ := c.wait(t)
			if r.How != Ended || r.Exit != 0 || len(r.Groups) != 1 {
				t.Fatalf("result %+v", r)
			}
			if isClosed(c.Gone()) {
				t.Fatal("Gone is closed and sleep still runs")
			}
			// What the model is told to do works.
			line := killLine(r.Groups)
			if text := c.text(r); !strings.HasSuffix(text, "It left processes running. To stop them: "+line+"]") {
				t.Errorf("text %q", text)
			}
			killer, _ := start(t, line)
			if r, out := killer.wait(t); r.Exit != 0 {
				t.Errorf("%s: %+v %s", line, r, out)
			}
			waitClosed(t, c.Gone())
		})
	}
}

// A helper that ends right after the shell is no process left behind, and
// what it wrote is in the output.
func TestShortHelper(t *testing.T) {
	setVar(t, &settle, 2*time.Second)
	c, _ := start(t, "(sleep 0.02; echo late) & echo first")
	r, out := c.wait(t)
	if len(r.Groups) > 0 || out != "first\nlate\n" {
		t.Errorf("result %+v, output %q", r, out)
	}
}

func TestStop(t *testing.T) {
	tests := []struct{ name, command, out string }{
		{"polite", "exec 2>/dev/null; trap 'echo closing; exit 0' TERM; echo ready; while :; do sleep 0.01; done", "ready\nclosing\n"},
		{"deaf", "trap '' TERM; echo ready; while :; do sleep 0.01; done", "ready\n"},
		{"suspended", "echo ready; kill -STOP $$", "ready\n"},
		{"other group", "set -m; (trap '' TERM; echo ready; while :; do sleep 0.01; done) & wait", "ready\n"},
		// Each process ends at once and leaves the next one behind.
		{"fork loop", "trap '' TERM; hop() { sleep 0.01; hop & }; hop & hop & hop & echo ready; wait; sleep 1000", "ready\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setVar(t, &grace, 500*time.Millisecond)
			if tt.name == "polite" {
				setVar(t, &grace, 20*time.Second)
			}
			c, out := start(t, tt.command)
			out.waitReady(t)
			if stuck := c.Stop(); len(stuck) > 0 {
				t.Errorf("could not end %v", stuck)
			}
			r, text := c.wait(t)
			if r.How != Stopped || r.Reason != "" || text != tt.out {
				t.Errorf("result %+v, output %q", r, text)
			}
			waitClosed(t, c.Gone())
			if left, err := session(c.PID); err != nil || len(left) > 0 {
				t.Errorf("left %+v, %v", left, err)
			}
		})
	}
}

func TestStopLeftBehind(t *testing.T) {
	c, _ := start(t, "sleep 1000 & exit 4")
	c.wait(t)
	if stuck := c.Stop(); len(stuck) > 0 {
		t.Errorf("could not end %v", stuck)
	}
	waitClosed(t, c.Gone())
	if r, _ := c.wait(t); r.How != Ended || r.Exit != 4 {
		t.Errorf("the result changed to %+v", r)
	}
	if stuck := c.Stop(); stuck != nil {
		t.Errorf("a stop when all is gone gave %v", stuck)
	}
}

// The chain is easily missed by one look at the table, and dies of nothing
// but a kill.
func TestForkingLeftBehind(t *testing.T) {
	setVar(t, &grace, 500*time.Millisecond)
	for range 3 {
		c, _ := start(t, forking+" echo ready")
		if r, _ := c.wait(t); r.How != Ended || len(r.Groups) != 1 {
			t.Fatalf("result %+v", r)
		}
		for range 200 {
			if members, err := look(c.members); err != nil || len(members) == 0 {
				t.Fatalf("the chain was not seen: %v", err)
			}
		}
		if isClosed(c.Gone()) {
			t.Fatal("Gone is closed and the chain lives")
		}
		if stuck := c.Stop(); len(stuck) > 0 {
			t.Errorf("could not end %v", stuck)
		}
		waitClosed(t, c.Gone())
	}
}

// Stop at the moment the command ends by itself.
func TestStopAtTheEnd(t *testing.T) {
	for range 30 {
		c, _ := start(t, "true")
		if stuck := c.Stop(); len(stuck) > 0 {
			t.Fatalf("could not end %v", stuck)
		}
		waitClosed(t, c.Done())
		waitClosed(t, c.Gone())
	}
}

// A process of another user, as sudo makes it, takes no signal from us.
func TestStuck(t *testing.T) {
	setVar(t, &grace, 100*time.Millisecond)
	setVar(t, &signal, func(int, unix.Signal) error { return unix.EPERM })
	c, out := start(t, "echo ready; exec sleep 1000")
	out.waitReady(t)

	if stuck := c.Stop(); len(stuck) != 1 || stuck[0] != c.PID {
		t.Fatalf("stuck %v, want %d", stuck, c.PID)
	}
	r, _ := c.wait(t)
	if r.How != Stopped || len(r.Stuck) != 1 {
		t.Errorf("result %+v", r)
	}
	if isClosed(c.Gone()) {
		t.Fatal("Gone is closed and the command lives")
	}

	// All who ask while a stop runs get its answer.
	began := time.Now()
	var all sync.WaitGroup
	for range 10 {
		all.Go(func() {
			if stuck := c.Stop(); len(stuck) != 1 {
				t.Errorf("stuck %v", stuck)
			}
		})
	}
	all.Wait()
	if took := time.Since(began); took > 8*2*grace {
		t.Errorf("ten stops at once took %v", took)
	}

	// It is still there to be stopped once that is possible.
	signal = unix.Kill
	if stuck := c.Stop(); len(stuck) > 0 {
		t.Errorf("could not end %v", stuck)
	}
	waitClosed(t, c.Gone())
}

// Zombies whose parent left the session and never asks for them.
func TestZombies(t *testing.T) {
	stop := filepath.Join(t.TempDir(), "stop")
	c, out := start(t, `perl -MPOSIX -e '
		$| = 1;
		for (1..3) { fork or exit }
		setsid;
		print "ready\n";
		select(undef, 0, 0, 0.02) until -e "`+stop+`";
		print "over\n"' & sleep 1000`)
	t.Cleanup(func() {
		if err := os.WriteFile(stop, nil, 0o600); err != nil {
			t.Error(err)
		}
	})
	out.waitReady(t)
	if stuck := c.Stop(); len(stuck) > 0 {
		t.Errorf("could not end %v", stuck)
	}
	waitClosed(t, c.Gone())
}

func TestLive(t *testing.T) {
	c, out := start(t, `head -c 300000 /dev/zero | tr '\0' x; for i in 1 2 3 4 5 6 7 8 9; do printf 'é\342'; sleep 0.05; printf '\202\254'; done`)
	r, _ := c.wait(t)
	out.mu.Lock()
	defer out.mu.Unlock()
	end := int64(0)
	for _, p := range out.pieces {
		if p.Offset < end || len(p.Data) > livePiece || !utf8.Valid(p.Data) {
			t.Fatalf("piece at %d after %d, %d bytes, valid %v", p.Offset, end, len(p.Data), utf8.Valid(p.Data))
		}
		end = p.Offset + int64(len(p.Data))
	}
	if end != r.Bytes {
		t.Errorf("Live ended at %d of %d", end, r.Bytes)
	}
}

func TestOutputLimit(t *testing.T) {
	setVar(t, &maxOutput, 1<<20)
	c, _ := start(t, "while :; do head -c 100000 /dev/zero | tr '\\0' x; done")
	r, _ := c.wait(t)
	if r.How != Stopped || r.Reason != "its output passed 1 MiB" || r.Bytes != 1<<20 {
		t.Errorf("result %+v", r)
	}
	waitClosed(t, c.Gone())
}

func TestNoRoom(t *testing.T) {
	setVar(t, &minFree, 1<<62)
	c, _ := start(t, "echo ready; sleep 1000")
	r, out := c.wait(t)
	if r.How != Stopped || r.Reason != "the disk is full" || out != "ready\n" {
		t.Errorf("result %+v, output %q", r, out)
	}
	waitClosed(t, c.Gone())
}

// smallDisk is made in each system's own way.
func TestFullDisk(t *testing.T) {
	disk := smallDisk(t)
	setVar(t, &minFree, 2<<20)
	spec := testSpec(t, "while :; do head -c 100000 /dev/zero 2>/dev/null; done")
	spec.Output = filepath.Join(disk, "c1.txt")
	c := startSpec(t, spec)
	r, _ := c.wait(t)
	if r.How != Stopped || r.Reason != "the disk is full" {
		t.Errorf("result %+v", r)
	}
	waitClosed(t, c.Gone())
}

func TestPanic(t *testing.T) {
	spec := testSpec(t, "echo ready; sleep 1000 & sleep 1000")
	spec.Live = func(Piece) { panic("no flour") }
	c := startSpec(t, spec)
	if r, _ := c.wait(t); r.How != Stopped || r.Reason != "an internal error: no flour" {
		t.Errorf("result %+v", r)
	}
	waitClosed(t, c.Gone())
	if left, err := session(c.PID); err != nil || len(left) > 0 {
		t.Errorf("left %+v, %v", left, err)
	}
}
