// Package keys keeps keys where the system keeps the user's passwords: in
// the keychain on macOS, and in the Secret Service (gnome-keyring,
// KeePassXC) on Linux. Any program that runs as the user can read them
// there.
//
// No key is ever in an error or in an argument of a program.
package keys

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

var (
	// ErrNotFound means that the store has no such key.
	ErrNotFound = errors.New("no key is stored")
	// ErrLocked means that the store wants the user's password first.
	ErrLocked = errors.New(lockedText)
)

// limit is the longest that one call may take.
var limit = longest

// The system's store, each call once. Changed by InMemory only.
var (
	get    = systemGet
	set    = systemSet
	remove = systemRemove
)

// Store is the system's store. It remembers the keys it has read, so the
// system is asked for each one once. It may be used by many at a time.
type Store struct {
	service string        // what the items are kept under
	turn    chan struct{} // holds a token while a call runs

	mu    sync.Mutex        // for the two maps; only a caller whose turn it is changes them
	known map[string][]byte // by account
	// unkept has the accounts whose known key the system could not keep, and
	// what it had at that time as far as is known, or nil for nothing.
	unkept map[string][]byte
}

// New gives the store with this program's keys.
func New() *Store { return open("deshi") }

func open(service string) *Store {
	return &Store{service: service, turn: make(chan struct{}, 1), known: map[string][]byte{}, unkept: map[string][]byte{}}
}

// Get reads the key of an account, or gives ErrNotFound. For one that is known it
// doesn't wait for its turn: the system may be asking the user for a password
// meanwhile, over another account.
func (s *Store) Get(ctx context.Context, account string) (key []byte, err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if known := s.knows(account); known != nil {
		return known, nil
	}
	err = s.call(ctx, func(ctx context.Context) error {
		if key = s.knows(account); key != nil { // another was faster
			return nil
		}
		read, err := get(ctx, s.service, account)
		if err != nil {
			return err
		}
		s.know(account, read)
		key = read
		return nil
	})
	return key, err
}

// knows gives the key if it is known, else nil.
func (s *Store) knows(account string) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return bytes.Clone(s.known[account])
}

// know is for a caller whose turn it is.
func (s *Store) know(account string, key []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.known[account] = bytes.Clone(key)
}

// Set keeps a key for an account, in place of the one before.
func (s *Store) Set(ctx context.Context, account string, key []byte) error {
	return s.call(ctx, func(ctx context.Context) error {
		s.drop(account)
		if err := set(ctx, s.service, account, key); err != nil {
			return err
		}
		s.know(account, key)
		return nil
	})
}

// Delete removes the key of an account. That there is none is no error.
func (s *Store) Delete(ctx context.Context, account string) error {
	return s.call(ctx, func(ctx context.Context) error {
		s.drop(account)
		if err := remove(ctx, s.service, account); !errors.Is(err, ErrNotFound) {
			return err
		}
		return nil
	})
}

// drop is for a caller whose turn it is.
func (s *Store) drop(account string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.known, account)
	delete(s.unkept, account)
}

// call does one thing at a time with the system's store, so that ten chats
// don't make it ask for the same password ten times.
func (s *Store) call(ctx context.Context, do func(context.Context) error) error {
	select {
	case s.turn <- struct{}{}:
		defer func() { <-s.turn }()
	case <-ctx.Done():
		return ctx.Err()
	}
	within, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	err := do(within)
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	case within.Err() != nil:
		return fmt.Errorf("the %s gave no answer in %s", storeName, limit.Round(time.Second))
	}
	return err
}
