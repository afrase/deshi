package connect

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
)

// A failed write or a key that matches the cached copy leaves the saved
// list valid for comparison.
func TestWhichKeyAListIsOf(t *testing.T) {
	s, keys := newStore(t)
	address := Connection{Name: "bakery", BaseURL: "https://oven.example"}
	must(t, s.Save(address))
	must(t, s.SetKey("bakery", []byte(madeUp)))
	full := Listing{Models: []Model{{ID: "rye"}}}
	must(t, s.SaveListing(get(t, s, "bakery"), full))
	refused := func(after string) {
		t.Helper()
		if err := s.SaveListing(get(t, s, "bakery"), Listing{}); !errors.Is(err, ErrLostAll) {
			t.Errorf("after %s: %v", after, err)
		}
	}
	refused("nothing")
	before := read(t, s)
	must(t, s.SetKey("bakery", []byte(madeUp)))
	refused("the same key")
	keys.fail = errors.New("locked")
	if err := s.SetKey("bakery", []byte("new")); !errors.Is(err, keys.fail) {
		t.Errorf("got %v", err)
	}
	keys.fail = nil
	refused("a key that could not be stored")
	must(t, s.Save(get(t, s, "bakery")))
	refused("a save that changes nothing")
	if read(t, s) != before {
		t.Errorf("the file has changed: %s", read(t, s))
	}

	was := get(t, s, "bakery")
	must(t, s.SetKey("bakery", []byte("new")))
	if err := s.SaveListing(was, full); err == nil {
		t.Error("the list for another key was kept")
	}
	must(t, s.SaveListing(get(t, s, "bakery"), Listing{}))
	must(t, s.SaveListing(get(t, s, "bakery"), full))
	refused("the first list for the new key")

	// While KeyEnv supplies the key, changing the stored key has no effect on refresh.
	c := get(t, s, "bakery")
	c.KeyEnv = "OVEN_KEY"
	must(t, s.Save(c))
	must(t, s.SaveListing(get(t, s, "bakery"), Listing{}))
	must(t, s.SaveListing(get(t, s, "bakery"), full))
	must(t, s.SetKey("bakery", []byte("newer")))
	refused("a key that is not used")
	c.KeyEnv = ""
	must(t, s.Save(c))
	must(t, s.SaveListing(get(t, s, "bakery"), Listing{}))
}

// A corrupt list must not block key changes. SaveListing can replace a bad
// entry only if it can read the rest of the file.
func TestListsThatCannotBeRead(t *testing.T) {
	s, _ := newStore(t)
	c := Connection{Name: "bakery", BaseURL: "https://oven.example"}
	must(t, s.Save(c))
	for _, text := range []string{`{"bakery":7}`, `{"bakery":`} {
		must(t, os.WriteFile(filepath.Join(s.home, modelsName), []byte(text), 0o600))
		must(t, s.SetKey("bakery", []byte(madeUp)))
		c.Headers = map[string]string{"X-Team": text}
		must(t, s.Save(c))
		if err := s.SaveListing(get(t, s, "bakery"), Listing{Models: []Model{{ID: "rye"}}}); (err == nil) != (text == `{"bakery":7}`) {
			t.Errorf("%s: %v", text, err)
		}
	}
}

// A key store read can prompt the user. Concurrent callers should need
// only one fresh read when another program changes the key.
func TestWhenAKeyIsReadAgain(t *testing.T) {
	s, keys := newStore(t)
	other := New(s.home, keys)
	must(t, s.Save(Connection{Name: "bakery", BaseURL: "https://oven.example"}))
	must(t, s.SetKey("bakery", []byte("first")))
	first := get(t, s, "bakery")
	reads := func(after string, c Connection, want int) {
		t.Helper()
		keys.fresh = 0
		var all sync.WaitGroup
		for range 5 {
			all.Go(func() {
				if _, err := s.Key(t.Context(), c); err != nil {
					t.Error(err)
				}
			})
		}
		all.Wait()
		if keys.fresh != want {
			t.Errorf("after %s it was read %d times, want %d", after, keys.fresh, want)
		}
	}
	reads("its own key", first, 0)
	c := first
	c.Headers = map[string]string{"X-Team": "rye"}
	must(t, s.Save(c))
	reads("its own header", get(t, s, "bakery"), 0)
	must(t, other.SetKey("bakery", []byte("second")))
	reads("another program's key", get(t, s, "bakery"), 1)
	reads("that, in a turn that began before", first, 0)

	// While KeyEnv supplies the key, a stored key change does not change Rev.
	c.KeyEnv = "OVEN_KEY"
	must(t, s.Save(c))
	must(t, other.SetKey("bakery", []byte("third")))
	c.KeyEnv = ""
	must(t, s.Save(c))
	reads("a key that was hidden", get(t, s, "bakery"), 1)

	keys.fail = errors.New("locked")
	must(t, other.change(func(f *file) error { f.entries[0].Rev = "another"; return f.entries[0].set(c) }))
	if _, err := s.Key(t.Context(), get(t, s, "bakery")); !errors.Is(err, keys.fail) {
		t.Errorf("a key that may be old was given: %v", err)
	}
}

// cached pauses after each read from memory until the test closes goOn.
// This lets the test change the key before the read updates the cache.
type cached struct {
	*memory

	turn, goOn chan struct{}
	mu         sync.Mutex
	known      map[string][]byte
}

func (c *cached) Known(name string) []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.known[name]
}

func (c *cached) Get(ctx context.Context, name string) ([]byte, error) {
	return c.read(ctx, name, false)
}

func (c *cached) Fresh(ctx context.Context, name string) ([]byte, error) {
	return c.read(ctx, name, true)
}

func (c *cached) read(ctx context.Context, name string, again bool) ([]byte, error) {
	c.turn <- struct{}{}
	defer func() { <-c.turn }()
	if known := c.Known(name); known != nil && !again {
		return known, nil
	}
	key, err := c.memory.Get(ctx, name)
	<-c.goOn
	c.mu.Lock()
	defer c.mu.Unlock()
	c.known[name] = key
	return key, err
}

// A read already in progress can return the old key. A caller that sees
// the new revision must get the new key.
func TestAKeyChangesWhileItIsRead(t *testing.T) {
	for name, seen := range map[string]bool{"the first read": false, "a read after the key was dropped": true} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				writer, keys := newStore(t)
				c := &cached{memory: keys, turn: make(chan struct{}, 1), goOn: make(chan struct{}), known: map[string][]byte{}}
				s := New(writer.home, c)
				must(t, writer.Save(Connection{Name: "bakery", BaseURL: "https://oven.example"}))
				must(t, writer.SetKey("bakery", []byte("first")))
				before := get(t, s, "bakery")
				if seen {
					s.see(revision{keyName("bakery", "https://oven.example"), before.rev})
				}
				var all sync.WaitGroup
				read := func(c Connection, want string) {
					all.Go(func() {
						if key, err := s.Key(t.Context(), c); err != nil || string(key) != want {
							t.Errorf("another key than that of its Rev, or %v", err)
						}
					})
					synctest.Wait()
				}
				read(before, "first")
				must(t, writer.SetKey("bakery", []byte("second")))
				read(get(t, s, "bakery"), "second")
				close(c.goOn)
				all.Wait()
			})
		})
	}
}

// Reusing a connection name must not let an old request replace the new list.
func TestAConnectionMadeAnew(t *testing.T) {
	s, _ := newStore(t)
	c := Connection{Name: "bakery", BaseURL: "https://oven.example"}
	for _, variable := range []string{"", "OVEN_KEY"} {
		c.KeyEnv = variable
		var made []Connection
		for _, key := range []string{madeUp, "new"} {
			must(t, s.Save(c))
			must(t, s.SetKey("bakery", []byte(key)))
			made = append(made, get(t, s, "bakery"))
			must(t, s.Delete("bakery"))
		}
		must(t, s.Save(c))
		for _, was := range made {
			if err := s.SaveListing(was, Listing{Models: []Model{{ID: "rye"}}}); err == nil {
				t.Errorf("with the variable %q the list for one before was kept", variable)
			}
		}
		must(t, s.Delete("bakery"))
	}
}

// Ignore empty effort values from older versions, but still protect
// any valid levels that those versions saved.
func TestEffortsOfAnOlderVersion(t *testing.T) {
	for efforts, refused := range map[string]bool{`[]`: false, `[""]`: false, `["low",""]`: true} {
		s, _ := newStore(t)
		c := Connection{Name: "bakery", BaseURL: "https://oven.example"}
		must(t, s.Save(c))
		must(t, os.WriteFile(filepath.Join(s.home, modelsName), []byte(`{"bakery":{"from":"https://oven.example","models":[{"id":"rye","efforts":`+efforts+`}]}}`), 0o600))
		odd := Listing{Models: []Model{{ID: "rye"}}, Gaps: Gaps{Of: map[string]Gap{"rye": {Odd: true, Short: true}}}}
		if err := s.SaveListing(c, odd); errors.Is(err, ErrLostDetails) != refused {
			t.Errorf("%s: %v", efforts, err)
		}
	}
}
