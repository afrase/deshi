package files

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// holds names the variable that makes this test program take the lock at that
// path and keep it until it is killed.
const holds = "DESHI_TEST_HOLDS"

func TestMain(m *testing.M) {
	if path := os.Getenv(holds); path != "" {
		if _, err := Lock(context.Background(), path); err != nil {
			panic(err)
		}
		_, _ = os.Stdout.WriteString("held\n")
		_, _ = os.Stdin.Read(make([]byte, 1)) // ends with the test at the latest
		os.Exit(0)
	}
	m.Run()
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// waits checks that the lock isn't to be had.
func waits(t *testing.T, path string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*between)
	defer cancel()
	if _, err := Lock(ctx, path); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("the lock of another gave %v", err)
	}
}

func TestLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new", "lock")
	unlock, err := Lock(t.Context(), path)
	must(t, err)
	waits(t, path)

	came := make(chan error, 2)
	for _, ctx := range []context.Context{t.Context(), context.Background()} { // each way to wait
		go func() {
			again, err := Lock(ctx, path)
			if err == nil {
				again()
			}
			came <- err
		}()
	}
	unlock()
	must(t, <-came)
	must(t, <-came)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Lock(ctx, path); !errors.Is(err, context.Canceled) {
		t.Errorf("called off before: %v", err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("got %v, %v", info, err)
	}
	if _, err := Lock(t.Context(), filepath.Dir(path)); err == nil {
		t.Error("a folder was locked")
	}
}

// Another program's lock counts, and is free once that one is dead.
func TestLockOfAnotherProgram(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	self, err := os.Executable()
	must(t, err)
	other := exec.Command(self)
	other.Env = append(os.Environ(), holds+"="+path)
	in, err := other.StdinPipe()
	must(t, err)
	defer func() { _ = in.Close() }()
	out, err := other.StdoutPipe()
	must(t, err)
	must(t, other.Start())
	if line, err := bufio.NewReader(out).ReadString('\n'); line != "held\n" {
		t.Fatalf("got %q, %v", line, err)
	}
	waits(t, path)
	must(t, other.Process.Kill())
	_ = other.Wait()
	unlock, err := Lock(t.Context(), path)
	must(t, err)
	unlock()
}

func TestLocked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	var inside, done atomic.Int32
	var all sync.WaitGroup
	for range 20 {
		all.Go(func() {
			err := Locked(path, func() error {
				if n := inside.Add(1); n != 1 {
					t.Errorf("%d are in at once", n)
				}
				done.Add(1)
				inside.Add(-1)
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	if done.Load() != 20 {
		t.Errorf("got %d", done.Load())
	}
	broken := errors.New("burnt")
	if err := Locked(path, func() error { return broken }); !errors.Is(err, broken) {
		t.Errorf("got %v", err)
	}
	func() {
		defer func() { _ = recover() }()
		_ = Locked(path, func() error { panic("burnt") })
	}()
	must(t, Locked(path, func() error { return nil })) // it was let go
}

func TestJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file.json")
	v := json.RawMessage(`"as before"`)
	must(t, ReadJSON(path, &v))
	if string(v) != `"as before"` {
		t.Errorf("no file gave %s", v)
	}
	must(t, os.WriteFile(path, []byte("{}"), 0o644))
	must(t, WriteJSON(path, json.RawMessage(`{"b":1,"a":"<&>"}`)))
	data, err := os.ReadFile(path)
	must(t, err)
	if want := "{\n  \"b\": 1,\n  \"a\": \"<&>\"\n}\n"; string(data) != want {
		t.Errorf("got %q", data)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("got %v, %v", info, err)
	}
	must(t, os.WriteFile(path, []byte("{"), 0o600))
	if err := ReadJSON(path, &v); err == nil || !strings.Contains(err.Error(), path) {
		t.Errorf("a broken file gave %v", err)
	}
	if err := WriteJSON(path, json.RawMessage("{")); err == nil {
		t.Error("what is no JSON was written")
	}
}

// What can't be put in place leaves nothing behind.
func TestReplaceFails(t *testing.T) {
	folder := t.TempDir()
	path := filepath.Join(folder, "taken")
	must(t, os.MkdirAll(filepath.Join(path, "by a folder"), 0o700))
	if err := Replace(path, []byte("rye")); err == nil {
		t.Error("a folder was replaced")
	}
	left, err := os.ReadDir(folder)
	must(t, err)
	if len(left) != 1 {
		t.Errorf("there is %v", left)
	}
	if err := Replace(filepath.Join(folder, "gone", "x"), nil); err == nil {
		t.Error("a file was made in no folder")
	}
}

// A file that others read keeps its mode, and one that fails leaves nothing.
func TestReplaceIn(t *testing.T) {
	folder := t.TempDir()
	root, err := os.OpenRoot(folder)
	must(t, err)
	defer func() { must(t, root.Close()) }()
	must(t, os.Mkdir(filepath.Join(folder, "bed"), 0o700))
	must(t, os.Symlink("..", filepath.Join(folder, "out")))
	for _, mode := range []os.FileMode{0, 0o664, 0o600} {
		must(t, ReplaceIn(root, "bed/seeds", []byte("rye"), mode))
		info, err := os.Stat(filepath.Join(folder, "bed", "seeds"))
		must(t, err)
		if got := info.Mode(); got != mode && (mode != 0 || got&0o600 != 0o600 || got&^0o644 != 0) {
			t.Errorf("for %v it has %v", mode, got)
		}
	}
	if err := ReplaceIn(root, "out/seeds", []byte("rye"), 0); err == nil {
		t.Error("it wrote outside")
	}
	if err := ReplaceIn(root, "bed", []byte("rye"), 0); err == nil {
		t.Error("it replaced a folder")
	}
	for name, want := range map[string]int{".": 2, "bed": 1} {
		if entries, err := os.ReadDir(filepath.Join(folder, name)); err != nil || len(entries) != want {
			t.Errorf("%s has %v, %v", name, entries, err)
		}
	}
}
