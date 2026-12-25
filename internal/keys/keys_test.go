package keys

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// madeUp is a key as a vendor might write one.
const madeUp = "sk-" + "rye-0123456789"

func mustSet(t *testing.T, s *Store, account, key string) {
	t.Helper()
	if err := s.Set(t.Context(), account, []byte(key)); err != nil {
		t.Fatal(err)
	}
}

func wantKey(t *testing.T, s *Store, account, want string) {
	t.Helper()
	if got, err := s.Get(t.Context(), account); err != nil || string(got) != want {
		t.Fatalf("got %q, %v; want %q", got, err, want)
	}
}

func wantNone(t *testing.T, s *Store, account string) {
	t.Helper()
	if got, err := s.Get(t.Context(), account); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %q, %v; want ErrNotFound", got, err)
	}
}

// roundTrip uses a store that has nothing in it, and leaves it so. fresh
// gives the same store to a program that has read nothing yet.
func roundTrip(t *testing.T, fresh func() *Store) {
	t.Helper()
	const account = `bakery https://oven.example:443`
	wantNone(t, fresh(), account)
	for _, key := range []string{madeUp, "00ff", "base64:", "a\nb\x00\xff", strings.Repeat("rye", 6000), strings.Repeat("oat", 5000), strings.Repeat("rye", 800)} {
		writer := fresh()
		mustSet(t, writer, account, key)
		wantKey(t, writer, account, key)
		wantKey(t, fresh(), account, key)
	}
	s := fresh()
	wantKey(t, s, account, strings.Repeat("rye", 800))
	wantNone(t, s, "garden")
	for range 2 { // the second time there is nothing to delete
		if err := s.Delete(t.Context(), account); err != nil {
			t.Fatal(err)
		}
		wantNone(t, s, account)
		wantNone(t, fresh(), account)
	}
}

func TestRoundTrip(t *testing.T) {
	newFake(t)
	other := open("deshi other")
	mustSet(t, other, "bakery https://oven.example:443", "another program's")
	roundTrip(t, New)
	wantKey(t, open("deshi other"), "bakery https://oven.example:443", "another program's")
}

// TestRealStore writes to the user's own store, so it runs only when asked.
func TestRealStore(t *testing.T) {
	if os.Getenv("DESHI_KEYS_TEST") != "1" {
		t.Skip("DESHI_KEYS_TEST=1 runs it with this computer's own store")
	}
	fresh := func() *Store { return open("deshi test") }
	t.Cleanup(func() {
		if err := fresh().Delete(context.Background(), `bakery https://oven.example:443`); err != nil {
			t.Error(err)
		}
	})
	roundTrip(t, fresh)
}

// The system is asked once for a key, and a caller can't change what is
// remembered.
func TestReadOnce(t *testing.T) {
	f := newFake(t)
	mustSet(t, New(), "bakery", madeUp)
	s := New()
	before := f.reads(t)
	for range 3 {
		key, err := s.Get(t.Context(), "bakery")
		if err != nil || string(key) != madeUp {
			t.Fatalf("got %q, %v", key, err)
		}
		clear(key)
	}
	wantKey(t, s, "bakery", madeUp)
	if n := f.reads(t) - before; n != 1 {
		t.Errorf("the key was read %d times", n)
	}
}

func TestLocked(t *testing.T) {
	f := newFake(t)
	mustSet(t, New(), "bakery", madeUp)
	f.lock(t)
	if _, err := New().Get(t.Context(), "bakery"); !errors.Is(err, ErrLocked) {
		t.Errorf("reading: %v", err)
	}
	if err := New().Set(t.Context(), "bakery", []byte("new")); !errors.Is(err, ErrLocked) {
		t.Errorf("saving: %v", err)
	}
}

// A store that doesn't answer holds nobody for ever, neither the one who
// asks nor the one behind.
func TestNoAnswer(t *testing.T) {
	newFake(t).hang(t)
	was := limit
	t.Cleanup(func() { limit = was })

	limit = time.Hour
	s := New()
	first, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := s.Get(first, "bakery")
		done <- err
	}()
	for len(s.turn) == 0 {
		time.Sleep(time.Millisecond)
	}
	second, stop := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer stop()
	if _, err := s.Get(second, "bakery"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("behind another: %v", err)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("given up: %v", err)
	}

	limit = 100 * time.Millisecond
	if _, err := New().Get(t.Context(), "bakery"); err == nil || !strings.Contains(err.Error(), "gave no answer") {
		t.Errorf("over the limit: %v", err)
	}
}

// While the system asks the user for a password over one account, those that need
// the known key of another go on.
func TestAKnownKeyNeedsNoTurn(t *testing.T) {
	newFake(t)
	s := New()
	mustSet(t, s, "bakery", "crumb")
	busy, done, over := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(over)
		_ = s.call(context.Background(), func(context.Context) error {
			close(busy)
			<-done
			return nil
		})
	}()
	<-busy
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if key, err := s.Get(ctx, "bakery"); err != nil || string(key) != "crumb" {
		t.Errorf("got %q, %v", key, err)
	}
	close(done)
	<-over
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Get(gone, "bakery"); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
}
