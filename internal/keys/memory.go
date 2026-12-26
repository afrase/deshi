package keys

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
)

// Memory is a key store for tests. Programs that share it have separate caches.
type Memory struct {
	mu             sync.Mutex
	kept           map[string][]byte
	broken, locked bool
}

// Store gives one program access to m.
func (m *Memory) Store() *Store { return newStore(m) }

var errBroken = errors.New("there is no key store")

// Get reads an account from memory.
func (m *Memory) Get(_ context.Context, name string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case m.broken:
		return nil, errBroken
	case m.locked:
		return nil, ErrLocked
	}
	key, ok := m.kept[name]
	if !ok {
		return nil, ErrNotFound
	}
	return bytes.Clone(key), nil
}

// Set keeps a copy of the key.
func (m *Memory) Set(_ context.Context, name string, key []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case m.broken:
		return errBroken
	case m.locked:
		return ErrLocked
	}
	if m.kept == nil {
		m.kept = make(map[string][]byte)
	}
	m.kept[name] = bytes.Clone(key)
	return nil
}

// Delete forgets the key.
func (m *Memory) Delete(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.broken {
		return errBroken
	}
	delete(m.kept, name)
	return nil
}

// Broken takes this store away until the test ends.
func (m *Memory) Broken(t interface{ Cleanup(func()) }) {
	m.mu.Lock()
	defer m.mu.Unlock()
	before := m.broken
	m.broken = true
	t.Cleanup(func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.broken = before
	})
}

// Locked refuses to read or keep a key until the test ends.
func (m *Memory) Locked(t interface{ Cleanup(func()) }) {
	m.mu.Lock()
	defer m.mu.Unlock()
	before := m.locked
	m.locked = true
	t.Cleanup(func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.locked = before
	})
}

// inMemory has the keys of a whole test process, or nil. The system's backend looks
// here at each call, so nothing gets past it, not even a store that is open already.
var inMemory atomic.Pointer[Memory]

// InMemory keeps the keys of this process in memory from now on, and never lets it
// reach the system's store again. It gives the same memory each time.
func InMemory() *Memory {
	inMemory.CompareAndSwap(nil, &Memory{})
	return inMemory.Load()
}

// The command opens harnesses through the public API, which takes no key
// store. Only its tests register a private home, for the life of that test.
var testHomes sync.Map // absolute path to *Memory

// UseForHome shares m among the command's invocations in a temporary home.
func (m *Memory) UseForHome(home string) (release func()) {
	// Match the CLI's resolution of DESHI_HOME before it opens the harness.
	// A missing home would send the test to the user's own folder.
	if home == "" {
		panic("the test needs a temporary home")
	}
	absolute, err := filepath.Abs(home)
	if err != nil {
		panic(err)
	}
	if _, loaded := testHomes.LoadOrStore(absolute, m); loaded {
		panic("the test home already has a key store")
	}
	return func() { testHomes.Delete(absolute) }
}

// ForHome opens the system store unless a test owns this exact folder.
func ForHome(home string) *Store {
	if m, ok := testHomes.Load(home); ok {
		return m.(*Memory).Store() //nolint:forcetypeassert // only UseForHome registers a store
	}
	return New()
}
