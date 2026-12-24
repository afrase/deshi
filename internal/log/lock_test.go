package log

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func holderOf(t *testing.T, err error) Holder {
	t.Helper()
	busy, ok := errors.AsType[*BusyError](err)
	if !ok {
		t.Fatalf("got %v", err)
	}
	return busy.Holder
}

func TestLock(t *testing.T) {
	dir := t.TempDir()
	if err := Probe(dir); err != nil {
		t.Fatal(err)
	}
	l, err := Acquire(dir, "bakery")
	if err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"", strings.Repeat("serve ", 20), "bake"} { // a shorter one leaves nothing of a longer one
		if err := l.Tell(command); err != nil {
			t.Fatal(err)
		}
		_, err = Acquire(dir, "garden")
		h := holderOf(t, err)
		if h.Program != "bakery" || h.PID != os.Getpid() || h.Since.IsZero() || h.Command != command {
			t.Errorf("held by %+v", h)
		}
		if other := holderOf(t, Probe(dir)); other != h {
			t.Errorf("a probe says %+v", other)
		}
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	if l, err = Acquire(dir, "garden"); err != nil {
		t.Fatal(err)
	}
	// The lock counts, whatever the file says.
	if err := os.WriteFile(filepath.Join(dir, lockName), []byte("rye"), 0o600); err != nil {
		t.Fatal(err)
	}
	if h := holderOf(t, Probe(dir)); h != (Holder{}) {
		t.Errorf("held by %+v", h)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
}

func TestAStaleLock(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, lockName), []byte(`{"program":"bakery","pid":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := Acquire(dir, "garden") // its program is gone, and so is its lock
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
}

// On a full disk a chat can still be deleted, and nobody is told the name of
// a program that is gone.
func TestLockOnAFullDisk(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, lockName), []byte(`{"program":"bakery","pid":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var before unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_FSIZE, &before); err != nil {
		t.Fatal(err)
	}
	limit := func(l unix.Rlimit) {
		if err := unix.Setrlimit(unix.RLIMIT_FSIZE, &l); err != nil {
			t.Fatal(err)
		}
	}
	limit(unix.Rlimit{Cur: 0, Max: before.Max}) // every write to a file fails
	defer limit(before)
	l, err := Acquire(dir, "garden")
	if err != nil {
		t.Fatal(err)
	}
	if h := holderOf(t, Probe(dir)); h != (Holder{}) {
		t.Errorf("held by %+v", h)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
}
