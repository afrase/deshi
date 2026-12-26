package keys

import (
	"errors"
	"path/filepath"
	"testing"
)

// The test subprocess registers DESHI_HOME as given. The CLI passes its
// absolute path to the harness. Check the backend without ever using it.
func TestCommandHome(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	for _, home := range []string{dir, dir + "/", "home", "./home/"} {
		absolute, err := filepath.Abs(home)
		if err != nil {
			t.Fatal(err)
		}
		m := &Memory{}
		release := m.UseForHome(home)
		if ForHome(absolute).backend != m {
			t.Errorf("the command would use the system store for %q", home)
		}
		release()
		if ForHome(absolute).backend == m {
			t.Errorf("the command kept the store for %q", home)
		}
	}
}

// A program that has asked for its keys in memory leaves the system's store alone,
// also with a store that it has opened before.
func TestInMemory(t *testing.T) {
	newFake(t)
	before := New()
	mustSet(t, before, "bakery", madeUp)
	t.Cleanup(func() { inMemory.Store(nil) })
	m := InMemory()
	wantNone(t, New(), "bakery")
	mustSet(t, before, "garden", "thyme")
	wantKey(t, ForHome(t.TempDir()), "garden", "thyme")
	t.Run("locked", func(t *testing.T) {
		InMemory().Locked(t)
		if _, err := New().Get(t.Context(), "garden"); !errors.Is(err, ErrLocked) {
			t.Errorf("reading: %v", err)
		}
		if err := New().Set(t.Context(), "garden", []byte("sage")); !errors.Is(err, ErrLocked) {
			t.Errorf("saving: %v", err)
		}
	})
	wantKey(t, New(), "garden", "thyme")
	if err := New().Delete(t.Context(), "bakery"); err != nil || InMemory() != m {
		t.Errorf("deleting: %v, the same memory: %t", err, InMemory() == m)
	}
	inMemory.Store(nil)
	wantKey(t, New(), "bakery", madeUp)
	wantNone(t, New(), "garden")
}
