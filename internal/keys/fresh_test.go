package keys

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// trouble is what the system's store answers instead, if it isn't nil.
type trouble struct{ reading, writing error }

func breaks(t *testing.T) *trouble {
	t.Helper()
	fail := &trouble{}
	oldGet, oldSet := get, set
	t.Cleanup(func() { get, set = oldGet, oldSet })
	get = func(ctx context.Context, service, account string) ([]byte, error) {
		if fail.reading != nil {
			return nil, fail.reading
		}
		return oldGet(ctx, service, account)
	}
	set = func(ctx context.Context, service, account string, key []byte) error {
		if fail.writing != nil {
			return fail.writing
		}
		return oldSet(ctx, service, account, key)
	}
	return fail
}

func wantFresh(t *testing.T, s *Store, want string) {
	t.Helper()
	if got, err := s.Fresh(t.Context(), "bakery"); err != nil || string(got) != want {
		t.Fatalf("got %q, %v; want %q", got, err, want)
	}
}

func TestFresh(t *testing.T) {
	newFake(t)
	ours, theirs := New(), New()
	mustSet(t, ours, "bakery", "first")
	mustSet(t, theirs, "bakery", "second")
	wantKey(t, ours, "bakery", "first")
	wantFresh(t, ours, "second")
	wantKey(t, ours, "bakery", "second")
	key, err := ours.Fresh(t.Context(), "bakery")
	if err != nil {
		t.Fatal(err)
	}
	clear(key)
	wantKey(t, ours, "bakery", "second")
	if err := theirs.Delete(t.Context(), "bakery"); err != nil {
		t.Fatal(err)
	}
	if _, err := ours.Fresh(t.Context(), "bakery"); !errors.Is(err, ErrNotFound) {
		t.Errorf("got %v", err)
	}
	wantNone(t, ours, "bakery")
}

// What the system can't keep is known until the program ends, unless another
// program has something newer.
func TestNotKept(t *testing.T) {
	newFake(t)
	fail := breaks(t)
	burnt := errors.New("burnt")
	s, theirs := New(), New()
	keep := func(key string) {
		t.Helper()
		err := s.Keep(t.Context(), "bakery", []byte(key))
		if !errors.Is(err, ErrNotKept) || !errors.Is(err, burnt) || strings.Contains(err.Error(), key) {
			t.Fatalf("got %v", err)
		}
	}
	fail.writing = burnt
	keep("first")
	wantKey(t, s, "bakery", "first")
	wantFresh(t, s, "first")
	fail.reading = ErrLocked
	wantFresh(t, s, "first")
	fail.reading, fail.writing = nil, nil
	mustSet(t, theirs, "bakery", "theirs")
	wantFresh(t, s, "theirs")

	// Ours is newer than what was there, also if that could not be read then.
	fail.reading, fail.writing = ErrLocked, burnt
	keep("second")
	fail.reading = nil
	wantFresh(t, s, "second")

	// The next change stores it, also if it has nothing to change.
	folder := t.TempDir()
	same := func(_ context.Context, now []byte) ([]byte, error) {
		if string(now) != "second" {
			t.Errorf("got %q", now)
		}
		return nil, nil
	}
	if err := s.Update(t.Context(), folder, "bakery", same); !errors.Is(err, ErrNotKept) {
		t.Errorf("got %v", err)
	}
	fail.writing = nil
	if err := s.Update(t.Context(), folder, "bakery", same); err != nil {
		t.Error(err)
	}
	wantFresh(t, theirs, "second")

	// Deleted is deleted.
	fail.writing = burnt
	keep("third")
	if err := s.Delete(t.Context(), "bakery"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Fresh(t.Context(), "bakery"); !errors.Is(err, ErrNotFound) {
		t.Errorf("got %v", err)
	}
}

// A store that hangs has not kept it either.
func TestNotKeptInTime(t *testing.T) {
	newFake(t)
	was, oldSet := limit, set
	t.Cleanup(func() { limit, set = was, oldSet })
	limit = 10 * time.Millisecond
	set = func(ctx context.Context, _, _ string, _ []byte) error {
		<-ctx.Done()
		return ctx.Err()
	}
	s := New()
	if err := s.Keep(t.Context(), "bakery", []byte("first")); !errors.Is(err, ErrNotKept) {
		t.Errorf("got %v", err)
	}
	limit = was
	wantFresh(t, s, "first")
}

// Many programs need the next token at once. The server takes each token once,
// so only one may ask it.
func TestUpdate(t *testing.T) {
	newFake(t)
	folder := t.TempDir()
	mustSet(t, New(), "bakery", "token 0")
	asked := make(chan string, 100)
	const programs = 6
	done := make(chan error, programs)
	stores := make([]*Store, programs)
	for i := range stores {
		stores[i] = New()
		wantKey(t, stores[i], "bakery", "token 0")
	}
	for _, s := range stores {
		go func() {
			err := s.Update(context.Background(), folder, "bakery", func(_ context.Context, now []byte) ([]byte, error) {
				if string(now) != "token 0" {
					return nil, nil // another was faster
				}
				asked <- string(now)
				return []byte("token 1"), nil
			})
			key, getErr := s.Get(context.Background(), "bakery")
			if err = errors.Join(err, getErr); err == nil && string(key) != "token 1" {
				err = fmt.Errorf("got %q", key)
			}
			done <- err
		}()
	}
	for range programs {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	if len(asked) != 1 {
		t.Errorf("the server was asked %d times", len(asked))
	}
}

func TestUpdateEnds(t *testing.T) {
	newFake(t)
	folder := t.TempDir()
	s := New()
	update := func(ctx context.Context, change func(context.Context, []byte) ([]byte, error)) error {
		return s.Update(ctx, folder, "bakery", change)
	}
	never := func(context.Context, []byte) ([]byte, error) {
		t.Error("it was called")
		return nil, nil
	}

	// Nobody waits any more, but the new token is there and must not be lost.
	ctx, cancel := context.WithCancel(t.Context())
	if err := update(ctx, func(_ context.Context, now []byte) ([]byte, error) {
		if now != nil {
			t.Errorf("got %q", now)
		}
		cancel()
		return []byte("first"), nil
	}); err != nil {
		t.Error(err)
	}
	wantFresh(t, New(), "first")
	if err := update(ctx, never); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}

	burnt := errors.New("burnt")
	if err := update(t.Context(), func(context.Context, []byte) ([]byte, error) { return []byte("x"), burnt }); !errors.Is(err, burnt) {
		t.Errorf("got %v", err)
	}
	func() {
		defer func() { _ = recover() }()
		_ = update(t.Context(), func(context.Context, []byte) ([]byte, error) { panic("burnt") })
	}()
	wantFresh(t, s, "first")

	// Each account has a lock of its own, and nobody waits for ever.
	unlock, err := Lock(t.Context(), folder, "bakery")
	if err != nil {
		t.Fatal(err)
	}
	within, stop := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer stop()
	if err := update(within, never); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
	if err := s.Update(t.Context(), folder, "garden", func(context.Context, []byte) ([]byte, error) { return []byte("g"), nil }); err != nil {
		t.Error(err)
	}
	unlock()

	fail := breaks(t)
	fail.reading = ErrLocked
	if err := update(t.Context(), never); !errors.Is(err, ErrLocked) {
		t.Errorf("got %v", err)
	}
	locks, err := os.ReadDir(folder + "/locks")
	if err != nil || len(locks) != 2 {
		t.Errorf("got %v, %v", locks, err)
	}
}

func TestInMemoryKeepsLongKeys(t *testing.T) {
	oldGet, oldSet, oldRemove := get, set, remove
	t.Cleanup(func() { get, set, remove = oldGet, oldSet, oldRemove })
	InMemory()
	long := bytes.Repeat([]byte("rye"), 10000)
	if err := New().Keep(t.Context(), "bakery", long); err != nil {
		t.Fatal(err)
	}
	wantFresh(t, New(), string(long))
}
