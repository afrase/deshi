package skills

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/afrase/deshi/internal/files"
	"github.com/afrase/deshi/internal/orderedjson"
)

const (
	switchName  = "skills.json"
	lockName    = "skills.lock"
	fieldSkills = "skills" // of the file: {"skills": {"proof": false}}
	maxSwitches = 1 << 20  // the most that is read of the file, in bytes
)

// Path is the file that says which skills the user has turned off.
func (s *Store) Path() string { return filepath.Join(s.home, switchName) }

// Turn turns every skill of that name on or off. What else is in the file stays.
func (s *Store) Turn(name string, on bool) error {
	if !usable(name) {
		return fmt.Errorf("%q can't be a skill's name", Shorten(name, 40))
	}
	return files.ChangeObject(s.Path(), filepath.Join(s.home, lockName), maxSwitches, func(whole orderedjson.Object) (orderedjson.Object, error) {
		names, err := s.switches(whole)
		if err != nil {
			return nil, err
		}
		switch {
		case !on:
			names = names.With(name, json.RawMessage("false"))
		case names.Get(name) == nil:
			return nil, nil // it is on, and that is no reason to make a file
		default:
			names = slices.DeleteFunc(names, func(f orderedjson.Field) bool { return f.Name == name })
		}
		raw, err := orderedjson.Encode(names)
		return whole.With(fieldSkills, raw), err
	})
}

// off gives the names that are turned off.
func (s *Store) off() (map[string]bool, error) {
	whole, err := files.ReadObject(s.Path(), maxSwitches)
	if err != nil {
		return nil, err
	}
	names, err := s.switches(whole)
	if err != nil {
		return nil, err
	}
	off := map[string]bool{}
	for _, n := range names {
		off[n.Name] = string(n.Value) == "false"
	}
	return off, nil
}

func (s *Store) switches(whole orderedjson.Object) (orderedjson.Object, error) {
	raw := whole.Get(fieldSkills)
	if raw == nil || string(raw) == "null" {
		return nil, nil
	}
	names, err := orderedjson.ParseObject(raw)
	if err != nil {
		return nil, fmt.Errorf("%s can't be read: %q in it is not a JSON object", s.Path(), fieldSkills)
	}
	for _, n := range names {
		if value := string(n.Value); value != "true" && value != "false" {
			return nil, fmt.Errorf("%s can't be read: %q in its %q has to be true or false", s.Path(), Shorten(n.Name, 40), fieldSkills)
		}
	}
	return names, nil
}
