package servers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/afrase/deshi/internal/files"
	"github.com/afrase/deshi/internal/orderedjson"
)

const (
	serversName = "mcp.json"
	lockName    = "mcp.lock"
	fieldAll    = "mcpServers" // the one of a file's fields that is ours
)

// byteOrder is what some editors put at the start of a file.
const byteOrder = "\xef\xbb\xbf"

// The most that is read of a file, in bytes. A project's comes from anybody.
const (
	maxOwn     = 1 << 20
	maxProject = 256 << 10
)

// Store is the servers in one folder. Any number of programs may use the same
// folder.
type Store struct {
	home     string
	reserved []string // folded
}

// New gives the servers in home, a folder that is made when it is needed. The
// reserved names are those of the host's own servers: no server of a file can
// have one, nor one that only differs in its case and its separators.
func New(home string, reserved ...string) *Store {
	s := &Store{home: home}
	for _, name := range reserved {
		s.reserved = append(s.reserved, folded(name))
	}
	return s
}

// Path is the file with the user's own servers. It is their Source.
func (s *Store) Path() string { return filepath.Join(s.home, serversName) }

func (s *Store) lock() string { return filepath.Join(s.home, lockName) }

// List gives the user's own servers in the order of the file. One that can't be
// used is there with the reason. An error means that the file as a whole can't
// be read.
func (s *Store) List() ([]Server, error) {
	_, entries, err := s.read()
	if err != nil {
		return nil, err
	}
	return s.servers(ownFormat, s.Path(), entries), nil
}

func (s *Store) servers(f format, source string, entries orderedjson.Object) []Server {
	var all []Server
	for _, e := range entries {
		server := f.read(e.Name, source, e.Value)
		if err := s.checkName(e.Name); err != nil {
			server.Err = err
		}
		all = append(all, server)
	}
	return all
}

// Save adds a server, or changes the one of its name. Nothing else in the file
// changes. It fails if something would be lost that List could not show.
func (s *Store) Save(server Server) error {
	if err := s.checkName(server.Name); err != nil {
		return err
	}
	if err := server.checkToSave(); err != nil {
		return fmt.Errorf("the server %q can't be saved: %w", server.Name, err)
	}
	return s.change(func(entries orderedjson.Object) (orderedjson.Object, error) {
		old := entries.Get(server.Name)
		if err := ownFormat.keeps(old, server); err != nil {
			return nil, fmt.Errorf("the server %q can't be saved: %w", server.Name, err)
		}
		raw, err := ownFormat.write(old, server)
		return entries.With(server.Name, raw), err
	})
}

// SaveEntry puts an entry as somebody wrote it in place of the one of that name,
// or adds it. Nothing of the old one stays. It has to be one that can be used.
func (s *Store) SaveEntry(name string, entry json.RawMessage) error {
	if _, err := s.checkEntry(ownFormat, name, entry); err != nil {
		return err
	}
	return s.change(func(entries orderedjson.Object) (orderedjson.Object, error) { return entries.With(name, entry), nil })
}

func (s *Store) checkEntry(f format, name string, entry json.RawMessage) (Server, error) {
	if err := s.checkName(name); err != nil {
		return Server{}, err
	}
	var server Server
	err := checkJSON(entry)
	if err == nil {
		server = f.read(name, "", entry)
		err = server.Err
	}
	if err != nil {
		return Server{}, fmt.Errorf("the server %q can't be saved: %w", name, err)
	}
	return server, nil
}

// Turn turns a server on or off. Nothing else in its entry changes, so it works
// for one that can't be used too.
func (s *Store) Turn(name string, on bool) error {
	return s.change(func(entries orderedjson.Object) (orderedjson.Object, error) {
		raw := entries.Get(name)
		if raw == nil {
			return nil, noServer(name)
		}
		entry, err := orderedjson.ParseObject(raw)
		if err != nil {
			return nil, fmt.Errorf("the entry of the server %q is not a JSON object", start(name))
		}
		if on {
			entry = drop(entry, fieldEnabled)
		} else {
			entry = entry.With(fieldEnabled, json.RawMessage("false"))
		}
		raw, err = orderedjson.Encode(entry)
		return entries.With(name, raw), err
	})
}

func noServer(name string) error { return fmt.Errorf("there is no server %q", start(name)) }

// checkToSave is stricter than what a file may have: a field of the other kind
// would be lost without a word.
func (s Server) checkToSave() error {
	if err := s.check(); err != nil {
		return err
	}
	switch {
	case s.filled != nil:
		return errors.New("the values of its variables are filled in, and they don't belong in the file")
	case s.Kind == Local && (s.URL != "" || len(s.Headers) > 0 || s.OAuth != OAuth{}):
		return errors.New("a program has no url, no headers and no oauth")
	case s.Kind == Remote && (s.Command != "" || len(s.Args) > 0 || len(s.Env) > 0):
		return errors.New("a server with a url has no command, args or env")
	}
	return nil
}

// Remove takes a server out of the file, also one that can't be used, and
// forgets its tools. What the key store has for it is the caller's.
func (s *Store) Remove(name string) error {
	return s.change(func(entries orderedjson.Object) (orderedjson.Object, error) {
		return s.without(entries, s.Path(), name)
	})
}

// without is for a caller that has the lock.
func (s *Store) without(entries orderedjson.Object, source, name string) (orderedjson.Object, error) {
	if entries.Get(name) == nil {
		return nil, noServer(name)
	}
	return drop(entries, name), s.forget(source, name)
}

// drop takes the place of o, as With does.
func drop(o orderedjson.Object, name string) orderedjson.Object {
	return slices.DeleteFunc(o, func(f orderedjson.Field) bool { return f.Name == name })
}

var errDeadLink = errors.New("it is a link to nothing")

// read gives the file's object, and the servers in it.
func (s *Store) read() (whole, entries orderedjson.Object, err error) {
	f, err := os.Open(s.Path())
	if errors.Is(err, fs.ErrNotExist) {
		// What a link leads to may only be away for now, as on a disk that isn't there.
		if _, err := os.Lstat(s.Path()); err == nil {
			return nil, nil, fmt.Errorf("%s can't be read: %w", s.Path(), errDeadLink)
		}
		return orderedjson.Object{}, orderedjson.Object{}, nil
	}
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = f.Close() }()
	whole, entries, err = parse(f, maxOwn)
	if err != nil {
		return nil, nil, fmt.Errorf("%s can't be read: %w", s.Path(), err)
	}
	return whole, entries, nil
}

// change reads the servers, changes them and writes them back, while no other
// program does the same. A file that can't be read is left as it is.
func (s *Store) change(do func(orderedjson.Object) (orderedjson.Object, error)) error {
	return s.rewrite(func(whole, entries orderedjson.Object) (orderedjson.Object, error) {
		entries, err := do(entries)
		if err != nil {
			return nil, err
		}
		return with(whole, fieldAll, entries)
	})
}

func with(o orderedjson.Object, name string, value orderedjson.Object) (orderedjson.Object, error) {
	raw, err := orderedjson.Encode(value)
	return o.With(name, raw), err
}

// rewrite is change for all of the file.
func (s *Store) rewrite(do func(whole, entries orderedjson.Object) (orderedjson.Object, error)) error {
	return files.Locked(s.lock(), func() error {
		whole, entries, err := s.read()
		if err != nil {
			return err
		}
		if whole, err = do(whole, entries); err != nil {
			return err
		}
		raw, err := orderedjson.Encode(whole)
		if err != nil {
			return err
		}
		// Some keep such files elsewhere, with a link to them here.
		path := s.Path()
		if target, err := filepath.EvalSymlinks(path); err == nil {
			path = target
		}
		return files.WriteJSON(path, raw)
	})
}

// parse reads a file of servers: an object that has them by name. Of two with
// one name the last counts, as for every program that reads JSON.
func parse(r io.Reader, most int64) (whole, entries orderedjson.Object, err error) {
	data, err := io.ReadAll(io.LimitReader(r, most+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(data)) > most {
		return nil, nil, fmt.Errorf("it is larger than %d KB", most>>10)
	}
	data = bytes.TrimPrefix(data, []byte(byteOrder))
	if err := checkJSON(data); err != nil {
		return nil, nil, err
	}
	if whole, err = orderedjson.ParseObject(data); err != nil {
		return nil, nil, err
	}
	raw := whole.Get(fieldAll)
	if raw == nil && misplaced(whole) {
		return nil, nil, fmt.Errorf("the servers in it have to be in an object %q", fieldAll)
	}
	if raw == nil || string(raw) == "null" {
		return whole, orderedjson.Object{}, nil
	}
	if entries, err = orderedjson.ParseObject(raw); err != nil {
		return nil, nil, fmt.Errorf("%q in it is not a JSON object", fieldAll)
	}
	return whole, entries, nil
}

// checkJSON says in which line something is wrong.
func checkJSON(data []byte) error {
	var valid json.RawMessage
	err := json.Unmarshal(data, &valid)
	if at, ok := errors.AsType[*json.SyntaxError](err); ok {
		return fmt.Errorf("line %d is not JSON: %w", bytes.Count(data[:min(at.Offset, int64(len(data)))], []byte("\n"))+1, err)
	}
	return err
}

// misplaced says whether a file has servers where nobody looks for them: at its
// top, or in "servers", as some editors have it.
func misplaced(whole orderedjson.Object) bool {
	others, _ := orderedjson.ParseObject(whole.Get("servers")) // most have none
	return slices.ContainsFunc(slices.Concat(whole, others), func(f orderedjson.Field) bool {
		entry, err := orderedjson.ParseObject(f.Value)
		return err == nil && (entry.Get(fieldCommand) != nil || entry.Get(fieldURL) != nil)
	})
}
