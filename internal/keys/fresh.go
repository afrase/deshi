package keys

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/afrase/deshi/internal/files"
)

// ErrNotKept means that the store could not keep a key. It is known until this
// program ends.
var ErrNotKept = errors.New("it could not be stored, and is only known until this program ends")

// Fresh is Get, but it asks the system again: another program may have changed
// the key since. What Keep could not store counts as newer than what was there
// then.
func (s *Store) Fresh(ctx context.Context, account string) ([]byte, error) {
	key, _, err := s.fresh(ctx, account)
	return key, err
}

func (s *Store) fresh(ctx context.Context, account string) (key []byte, unkept bool, err error) {
	err = s.call(ctx, func(ctx context.Context) error {
		read, err := get(ctx, s.service, account)
		answered := err == nil || errors.Is(err, ErrNotFound) // else read is nil, and says nothing
		if was, ours := s.unkept[account]; ours && (!answered || bytes.Equal(read, was)) {
			key, unkept = s.knows(account), true
			return nil
		}
		if answered {
			s.drop(account)
		}
		if err != nil {
			return err
		}
		s.know(account, read)
		key = read
		return nil
	})
	return key, unkept, err
}

// Keep is Set for a key that can't be had again, as one that a server gives once
// for the one before. So it goes on when ctx is done. What the system can't keep
// is known until the program ends, and the error is ErrNotKept.
func (s *Store) Keep(ctx context.Context, account string, key []byte) error {
	err := s.call(context.WithoutCancel(ctx), func(ctx context.Context) error {
		before := s.knows(account)
		s.drop(account)
		s.know(account, key)
		err := set(ctx, s.service, account, key)
		if err == nil {
			return nil
		}
		has, readErr := get(ctx, s.service, account)
		if readErr != nil && !errors.Is(readErr, ErrNotFound) {
			has = before
		}
		s.unkept[account] = has
		return err
	})
	if err != nil { // also that the store gave no answer
		return fmt.Errorf("%w: %w", ErrNotKept, err)
	}
	return nil
}

// Lock keeps every other program that uses the same folder from changing the key
// of an account in Update, or with a Lock of its own. It waits until ctx is done
// at most.
func Lock(ctx context.Context, folder, account string) (unlock func(), err error) {
	sum := sha256.Sum256([]byte(account)) // a name for a file
	return files.Lock(ctx, filepath.Join(folder, "locks", hex.EncodeToString(sum[:8])+".lock"))
}

// Update changes a key that depends on the one before, as a token that a server
// takes only once to give the next. While change runs no other Update has the
// account, in no program that uses the same folder. So it may ask a server, with
// a time limit in ctx.
//
// change gets the key as the system has it now, or nil if there is none. It may
// be another than the caller knows, because another program was faster, and
// nothing has to be done then. What it gives is kept as Keep does it, with the
// same error if that fails, and nil changes nothing.
func (s *Store) Update(ctx context.Context, folder, account string, change func(ctx context.Context, now []byte) ([]byte, error)) error {
	unlock, err := Lock(ctx, folder, account)
	if err != nil {
		return err
	}
	defer unlock()
	now, unkept, err := s.fresh(ctx, account)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	next, err := change(ctx, bytes.Clone(now))
	if err != nil {
		return err
	}
	if next == nil {
		if !unkept {
			return nil
		}
		next = now // the system may be able to by now
	}
	return s.Keep(ctx, account, next)
}
