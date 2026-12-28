package connect

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
)

// Keys is where the keys are kept, each under a name of its own. That a key
// to delete isn't there is no error.
type Keys interface {
	Get(ctx context.Context, name string) ([]byte, error)
	Set(ctx context.Context, name string, key []byte) error
	Delete(ctx context.Context, name string) error
}

// Store is the connections in one folder. Any number of programs may use
// the same folder.
type Store struct {
	home string
	keys Keys
}

// New gives the connections in home, a folder that is made when it is
// needed.
func New(home string, keys Keys) *Store { return &Store{home: home, keys: keys} }

// List gives the connections in the order they were made. One that can't
// be used, because somebody edited the file, is left out, and the error
// says why. The others are there also beside an error.
func (s *Store) List() ([]Connection, error) {
	f, err := s.read()
	if err != nil {
		return nil, err
	}
	var all []Connection
	var bad []error
	for _, e := range f.entries {
		c, err := e.connection()
		if err != nil {
			bad = append(bad, err)
			continue
		}
		all = append(all, c)
	}
	return all, errors.Join(bad...)
}

// Get gives the connection of that name.
func (s *Store) Get(name string) (Connection, error) {
	f, err := s.read()
	if err != nil {
		return Connection{}, err
	}
	i, err := f.find(name)
	if err != nil {
		return Connection{}, err
	}
	return f.entries[i].connection()
}

// Has says whether there is a connection of that name, also one that can't be used.
func (s *Store) Has(name string) (bool, error) {
	f, err := s.read()
	if err != nil {
		return false, err
	}
	_, err = f.find(name)
	return err == nil, nil
}

// Check says what is wrong with a connection, as Save does.
func (*Store) Check(c Connection) error { return c.check() }

// Save adds a connection, or changes the one of its name. If the address
// is on another host than before, the stored key is deleted and has to be
// given again: it was not meant for that host.
func (s *Store) Save(c Connection) error {
	if err := c.check(); err != nil {
		return err
	}
	return s.change(func(f *file) error {
		i, err := f.find(c.Name)
		if err != nil {
			f.entries = append(f.entries, entry{})
			i = len(f.entries) - 1
		}
		e := &f.entries[i]
		origin, _ := c.origin() // it was checked
		if err := s.dropKey(e, origin); err != nil {
			return err
		}
		return e.set(c)
	})
}

// SetKey stores the key of a connection, for the address it has now.
//
//nolint:contextcheck // the key store has a time limit of its own
func (s *Store) SetKey(name string, key []byte) error {
	key = bytes.TrimSpace(key)
	if len(key) == 0 {
		return errors.New("the key is empty")
	}
	if slices.ContainsFunc(key, func(b byte) bool { return b <= ' ' || b > '~' }) {
		return errors.New("the key has a space, a line break or another character in it that no key has")
	}
	return s.change(func(f *file) error {
		i, err := f.find(name)
		if err != nil {
			return err
		}
		e := &f.entries[i]
		c, err := e.connection()
		if err != nil {
			return err
		}
		origin, _ := c.origin() // it was checked
		if err := s.dropKey(e, origin); err != nil {
			return err
		}
		if err := s.keys.Set(context.Background(), keyName(name, origin), key); err != nil {
			return err
		}
		e.KeyFor = origin
		return e.set(c)
	})
}

// Key reads the stored key of a connection. It is nil if none was stored
// for the address in c. A variable that c names is the caller's to read.
func (s *Store) Key(ctx context.Context, c Connection) ([]byte, error) {
	if !c.HasKey {
		return nil, nil
	}
	origin, err := c.origin()
	if err != nil {
		return nil, err
	}
	return s.keys.Get(ctx, keyName(c.Name, origin))
}

// Delete removes a connection, its key and its models.
func (s *Store) Delete(name string) error {
	return s.change(func(f *file) error {
		i, err := f.find(name)
		if err != nil {
			return err
		}
		if err := s.dropKey(&f.entries[i], ""); err != nil {
			return err
		}
		f.entries = slices.Delete(f.entries, i, i+1)
		return s.dropModels(name)
	})
}

// dropKey deletes the stored key, unless it is for the origin to keep.
//
//nolint:contextcheck // the key store has a time limit of its own
func (s *Store) dropKey(e *entry, keep string) error {
	if e.KeyFor == "" || e.KeyFor == keep {
		return nil
	}
	if err := s.keys.Delete(context.Background(), keyName(e.Name, e.KeyFor)); err != nil {
		return fmt.Errorf("the stored key could not be deleted: %w", err)
	}
	e.KeyFor = ""
	return nil
}

// keyName has the host in it. So a key can't be found for another host,
// also when the file was edited by hand or another program has just
// changed the address.
func keyName(name, origin string) string { return name + " " + origin }
