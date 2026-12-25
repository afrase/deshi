package keys

import (
	"bytes"
	"context"
	"errors"
	"sync"
)

// InMemory puts all keys in this program's memory from now on, in place of
// the system's store. It is for the tests of the packages above: none may
// touch the keys of whoever runs it.
func InMemory() {
	var kept sync.Map // the key by service and account
	get = func(_ context.Context, service, account string) ([]byte, error) {
		key, ok := kept.Load([2]string{service, account})
		if !ok {
			return nil, ErrNotFound
		}
		return bytes.Clone(key.([]byte)), nil //nolint:forcetypeassert // set puts in nothing else
	}
	set = func(_ context.Context, service, account string, key []byte) error {
		kept.Store([2]string{service, account}, bytes.Clone(key))
		return nil
	}
	remove = func(_ context.Context, service, account string) error {
		kept.Delete([2]string{service, account})
		return nil
	}
}

// Broken takes the store away until a test ends, after InMemory.
func Broken(t interface{ Cleanup(f func()) }) {
	oldGet, oldSet, oldRemove := get, set, remove
	t.Cleanup(func() { get, set, remove = oldGet, oldSet, oldRemove })
	gone := errors.New("there is no key store")
	get = func(context.Context, string, string) ([]byte, error) { return nil, gone }
	set = func(context.Context, string, string, []byte) error { return gone }
	remove = func(context.Context, string, string) error { return gone }
}

// Locked lets nobody read until a test ends, after InMemory.
func Locked(t interface{ Cleanup(f func()) }) {
	old := get
	t.Cleanup(func() { get = old })
	get = func(context.Context, string, string) ([]byte, error) { return nil, ErrLocked }
}
