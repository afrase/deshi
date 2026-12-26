// Package skills finds the skills for a folder: instructions for certain tasks, in
// the format of agentskills.io. It changes none of them, and runs nothing of what
// they say.
package skills

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"

	"github.com/afrase/deshi/internal/files"
	"github.com/afrase/deshi/internal/project"
)

// maxEntries is how many entries of a place are read. More are no set of skills.
const maxEntries = 2000

// Place is a folder with skills.
type Place struct {
	Folder  string // absolute
	Project bool   // else it is the user's own
	Shared  bool   // .agents/skills, which many agents read
	Err     error  // why it can't be read; nil also if it isn't there
}

// place is one that was looked at.
type place struct {
	Place

	there bool
	names []string // of all that is in it
}

// kinds are the folders that count in each folder, those that win first.
var kinds = [...]struct {
	path   string
	shared bool
}{{filepath.Join(".agents", "skills"), true}, {filepath.Join(".claude", "skills"), false}}

// Store finds skills, and keeps which of them the user has turned off.
type Store struct {
	home string // of the harness, where the switches are
	user string // the user's home folder; "" if nobody knows it
}

// New is for the switches in home. user is the user's home folder, or "".
func New(home, user string) *Store {
	if !filepath.IsAbs(user) {
		user = ""
	}
	return &Store{home: home, user: user}
}

// Places gives the folders where skills are looked for in a chat in folder, an
// absolute path, those that win first, also those that aren't there. "" is for the
// user's own alone. Beside an error, which is about folder, they are there too.
func (s *Store) Places(folder string) ([]Place, error) {
	all, err := s.look(folder)
	places := make([]Place, len(all))
	for i, p := range all {
		places[i] = p.Place
	}
	return places, err
}

func (s *Store) look(folder string) (all []place, err error) {
	if folder != "" {
		all, err = projectPlaces(folder, s.user)
	}
	if s.user != "" {
		for _, k := range kinds {
			all = append(all, read(Place{Folder: filepath.Join(s.user, k.path), Shared: k.shared}))
		}
	}
	return all, err
}

// projectPlaces goes from folder up to the top of the repository. In no repository
// only folder itself counts, since anybody can write to some of the folders above.
// The home folder and those above it are no project.
//
// What git doesn't keep is missing in a new worktree. So for each kind that the top
// of one lacks, that of the main one stands in. If nobody can reach that one now, the
// place says so.
func projectPlaces(folder, home string) ([]place, error) {
	if !filepath.IsAbs(folder) {
		return nil, fmt.Errorf("the folder %q is not an absolute path", folder)
	}
	folder, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return nil, err
	}
	top := project.Repository(folder)
	main, away := project.MainWorktree(top), project.RepositoryAway(top)
	standsIn := main != top && !project.Holds(main, home)
	var all []place
	for dir := folder; !project.Holds(dir, home); dir = filepath.Dir(dir) {
		for _, k := range kinds {
			p := read(Place{Folder: filepath.Join(dir, k.path), Project: true, Shared: k.shared})
			if dir == top && !p.there {
				p.Err = away
				if standsIn {
					if other := read(Place{Folder: filepath.Join(main, k.path), Project: true, Shared: k.shared}); other.there {
						p = other
					}
				}
			}
			all = append(all, p)
		}
		if dir == top || dir == filepath.Dir(dir) {
			break
		}
	}
	return all, nil
}

// read looks what is in a place.
func read(p Place) place {
	// Opening a pipe would else wait for somebody to write to it.
	f, err := os.OpenFile(p.Folder, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NONBLOCK, 0)
	if err != nil {
		p.Err = missing(p.Folder, err)
		return place{Place: p, there: p.Err != nil}
	}
	defer func() { _ = f.Close() }()
	names, err := f.Readdirnames(maxEntries + 1)
	switch {
	case err != nil && !errors.Is(err, io.EOF):
		p.Err = reason(err)
	case len(names) > maxEntries:
		p.Err = fmt.Errorf("it has more than %d entries", maxEntries)
	default:
		return place{Place: p, there: true, names: names}
	}
	return place{Place: p, there: true}
}

// missing says why a place could not be opened, or nil if nothing is there.
func missing(folder string, err error) error {
	_, there := os.Lstat(folder)
	switch {
	case errors.Is(err, unix.ENOTDIR) && errors.Is(there, unix.ENOTDIR): // the folder around it is a file
		return nil
	case !errors.Is(err, fs.ErrNotExist):
		return reason(err)
	case isDeadLink(folder) || isDeadLink(filepath.Dir(folder)):
		return files.ErrDeadLink
	}
	return nil
}

func isDeadLink(path string) bool {
	if _, err := os.Lstat(path); err != nil {
		return false
	}
	_, err := os.Stat(path)
	return errors.Is(err, fs.ErrNotExist)
}

// reason leaves the path out, which stands beside it.
func reason(err error) error {
	if e, ok := errors.AsType[*fs.PathError](err); ok {
		return cmp.Or(e.Err, err)
	}
	return err
}
