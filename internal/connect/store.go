package connect

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
)

// Keys is where the keys are kept, each under a name of its own. That a key
// to delete isn't there is no error.
type Keys interface {
	Get(ctx context.Context, name string) ([]byte, error)
	Set(ctx context.Context, name string, key []byte) error
	Delete(ctx context.Context, name string) error
	// Known returns the cached key or nil without asking the system.
	Known(name string) []byte
	// Fresh bypasses the cache because another program may have changed the key.
	Fresh(ctx context.Context, name string) ([]byte, error)
}

// Store is the connections in one folder. Any number of programs may use
// the same folder.
type Store struct {
	home string
	keys Keys
	turn chan struct{} // holds a token while the system is asked for a key

	mu   sync.Mutex
	seen map[revision]bool // revisions for which we can reuse the cached key
}

// revision is the Rev of a connection, and the name of its key.
type revision struct{ key, rev string }

// New gives the connections in home, a folder that is made when it is
// needed.
func New(home string, keys Keys) *Store {
	return &Store{home: home, keys: keys, turn: make(chan struct{}, 1), seen: map[revision]bool{}}
}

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
		if e.KeyEnv != c.KeyEnv || !maps.Equal(e.Headers, c.Headers) { // headers can also carry credentials
			was := revision{keyName(c.Name, origin), e.Rev}
			e.Rev = rand.Text()
			// While KeyEnv supplies the key, another program can change the
			// stored key without changing Rev.
			if e.KeyEnv == "" && s.hasSeen(was) {
				s.see(revision{was.key, e.Rev})
			}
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
		stored := keyName(name, origin)
		same := e.KeyFor != "" && s.hasSeen(revision{stored, e.Rev}) && bytes.Equal(s.keys.Known(stored), key)
		if err := s.keys.Set(context.Background(), stored, key); err != nil {
			return err
		}
		e.KeyFor = origin
		if !same && e.KeyEnv == "" { // KeyEnv takes precedence over the stored key
			e.Rev = rand.Text()
		}
		s.see(revision{stored, e.Rev})
		return e.set(c)
	})
}

// Key returns the stored key for this address, or nil if there is none.
// The caller handles KeyEnv. An unseen revision forces a fresh read
// because another program may have changed the stored key.
func (s *Store) Key(ctx context.Context, c Connection) ([]byte, error) {
	if !c.HasKey {
		return nil, nil
	}
	origin, err := c.origin()
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r := revision{keyName(c.Name, origin), c.rev}
	if s.hasSeen(r) { // check the revision before reading a cache that can change
		if known := s.keys.Known(r.key); known != nil {
			return known, nil
		}
	}
	// Serialize reads so a request for a new revision cannot reuse the
	// result of a read that began before the key changed.
	select {
	case s.turn <- struct{}{}:
		defer func() { <-s.turn }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	read := s.keys.Get
	if s.keys.Known(r.key) != nil && !s.hasSeen(r) {
		read = s.keys.Fresh
	}
	key, err := read(ctx, r.key)
	if err == nil {
		s.see(r)
	}
	return key, err
}

func (s *Store) hasSeen(r revision) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seen[r]
}

func (s *Store) see(r revision) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seen[r] = true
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
