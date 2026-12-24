package shell

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// A program that left the session is out of reach, and can go on writing.
func TestEscaped(t *testing.T) {
	stop := filepath.Join(t.TempDir(), "stop")
	c, out := start(t, `perl -MPOSIX -MTime::HiRes=usleep -e '
		$| = 1;
		fork and exit;
		setsid;
		print "ready\n";
		usleep(20000) until -e "`+stop+`" or time - $^T > 60;
		print "over\n"' ; exit 2`)
	out.waitReady(t)
	c.wait(t)
	waitClosed(t, c.Gone())
	if err := os.WriteFile(stop, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitEmpty(t, c)
	if text, err := os.ReadFile(c.spec.Output); err != nil || string(text) != "ready\nover\n" {
		t.Errorf("output %q, %v", text, err)
	}
}

// waitEmpty waits until no process holds the command's output, which shows
// better than the process table that all are gone.
func waitEmpty(t *testing.T, c *Command) {
	t.Helper()
	for until := time.Now().Add(10 * time.Second); c.out.conn.Control(func(uintptr) {}) == nil; {
		if time.Now().After(until) {
			t.Fatal("someone still holds the output")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestOutputLimit(t *testing.T) {
	setVar(t, &maxOutput, 1<<20)
	c, _ := start(t, "while [ $SECONDS -lt 60 ]; do head -c 100000 /dev/zero | tr '\\0' x; done")
	r, _ := c.wait(t)
	if r.How != Stopped || r.Reason != "its output passed 1 MiB" || r.Bytes != 1<<20 {
		t.Errorf("result %+v", r)
	}
	waitClosed(t, c.Gone())
}

// A command that has ended keeps its exit code, also when it passed the
// limit just before.
func TestOutputLimitAtTheEnd(t *testing.T) {
	setVar(t, &maxOutput, 10)
	for range 10 {
		// Its goroutine is held up until both have happened.
		started := make(chan *Command, 1)
		var once sync.Once
		spec := testSpec(t, "echo flour; until [ -e go ] || [ $SECONDS -gt 60 ]; do sleep 0.02; done; echo salt and rye; exit 3")
		spec.Live = func(Piece) {
			once.Do(func() {
				c := <-started
				if err := os.WriteFile(filepath.Join(spec.Dir, "go"), nil, 0o600); err != nil {
					t.Error(err)
				}
				waitBoth(t, c)
			})
		}
		c := startSpec(t, spec)
		started <- c
		r, out := c.wait(t)
		if r.How != Ended || r.Exit != 3 || r.Reason == "" || out != "flour\nsalt\n" {
			t.Errorf("result %+v, output %q", r, out)
		}
	}
}

// waitBoth waits for the end of the shell and for the limit.
func waitBoth(t *testing.T, c *Command) {
	t.Helper()
	for until := time.Now().Add(30 * time.Second); time.Now().Before(until); time.Sleep(time.Millisecond) {
		if p, ok := readProcess(c.PID); ok && !p.live && len(c.exited) > 0 && isClosed(c.out.full) {
			return
		}
	}
	t.Error("the shell did not end at its limit")
}

// The result waits for output that is still on its way to the file.
func TestSlowCopy(t *testing.T) {
	c, _ := start(t, "until [ -e go ] || [ $SECONDS -gt 60 ]; do sleep 0.02; done; echo flour")
	c.out.mu.Lock()
	err := os.WriteFile(filepath.Join(c.spec.Dir, "go"), nil, 0o600)
	early := false
	select {
	case <-c.Done():
		early = true
	case <-time.After(500 * time.Millisecond):
	}
	c.out.mu.Unlock()
	if r, out := c.wait(t); err != nil || early || out != "flour\n" {
		t.Errorf("done before the copy: %v, %+v, output %q, %v", early, r, out, err)
	}
}

func TestLateReason(t *testing.T) {
	setVar(t, &maxOutput, 1<<20)
	more := filepath.Join(t.TempDir(), "more")
	c, _ := start(t, "(until [ -e "+more+" ] || [ $SECONDS -gt 60 ]; do sleep 0.02; done; exec cat /dev/zero) & echo ready")
	r, _ := c.wait(t)
	if r.How != Ended || r.Reason != "" || len(r.Groups) != 1 {
		t.Fatalf("result %+v", r)
	}
	if err := os.WriteFile(more, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, c.Gone())
	if c.LateReason() != "its output passed 1 MiB" {
		t.Errorf("late reason %q", c.LateReason())
	}
}

// smallDisk is made in each system's own way.
func TestFullDisk(t *testing.T) {
	disk := smallDisk(t)
	run := func(name, command string) (Result, string) {
		spec := testSpec(t, command)
		spec.Output = filepath.Join(disk, name)
		c := startSpec(t, spec)
		r, out := c.wait(t)
		waitClosed(t, c.Gone())
		return r, out
	}
	if r, _ := run("c1.txt", "cat /dev/zero"); r.How != Stopped || r.Reason != "the disk is full" {
		t.Errorf("filling the disk: %+v", r)
	}
	// The disk is still nearly full. What writes nothing isn't disturbed, so the
	// agent can make room.
	if r, out := run("c2.txt", "sleep 0.4; rm "+filepath.Join(disk, "c1.txt")+"; echo freed; exit 3"); r.How != Ended || r.Exit != 3 || r.Reason != "" || out != "freed\n" {
		t.Errorf("making room: %+v, output %q", r, out)
	}
}
