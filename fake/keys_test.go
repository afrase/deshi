package fake

import (
	"errors"
	"testing"

	"github.com/afrase/deshi/internal/keys"
)

func TestMain(m *testing.M) {
	KeysInMemory(m)
	m.Run()
}

func TestLockKeys(t *testing.T) {
	t.Run("locked", func(t *testing.T) {
		LockKeys(t)
		if _, err := keys.New().Get(t.Context(), "bakery"); !errors.Is(err, keys.ErrLocked) {
			t.Fatalf("reading: %v", err) // and nothing is written, wherever that would go
		}
		if err := keys.New().Set(t.Context(), "bakery", []byte("rye")); !errors.Is(err, keys.ErrLocked) {
			t.Errorf("saving: %v", err)
		}
	})
	if t.Failed() {
		return
	}
	if err := keys.New().Set(t.Context(), "bakery", []byte("rye")); err != nil {
		t.Fatal(err)
	}
	if key, err := keys.ForHome(t.TempDir()).Get(t.Context(), "bakery"); err != nil || string(key) != "rye" {
		t.Errorf("got %q, %v", key, err)
	}
}
