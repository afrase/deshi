package keys

import (
	"bytes"
	"context"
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
