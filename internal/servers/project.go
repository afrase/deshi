package servers

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"

	"github.com/afrase/deshi/internal/instructions"
)

const projectName = ".mcp.json"

// Project gives the servers of the project that folder, an absolute path, is in:
// those of the nearest .mcp.json from there up to the top of the repository. In
// no repository only folder itself counts, since anybody can write to some of
// the folders above. home is the user's home folder, and a file there or above
// is of no project.
//
// The file is the one that Claude Code reads, and is read as it does it: a
// timeout is in milliseconds, and one under a second counts as none. In two
// things it is read otherwise. An entry with a url needs no type, and one with
// "enabled": false is off. A field that isn't known here, as headersHelper, does
// nothing.
//
// The file is somebody else's: a server in it is a program that they chose. Ask
// the user before one is started.
func (s *Store) Project(folder, home string) ([]Server, error) {
	if !filepath.IsAbs(folder) {
		return nil, fmt.Errorf("the folder %q is not an absolute path", folder)
	}
	folder, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return nil, err
	}
	top := instructions.Repository(folder)
	root, err := os.OpenRoot(top) // it opens no link that leads out
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	for dir := folder; !holds(dir, home); dir = filepath.Dir(dir) {
		path := filepath.Join(dir, projectName)
		servers, err := s.projectFile(root, path)
		if err == nil {
			return servers, nil
		}
		// One that can't be used hides those above it, as it would if it could.
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%s can't be read: %w", path, err)
		}
		if dir == top || dir == filepath.Dir(dir) {
			break
		}
	}
	return nil, nil
}

// holds says whether dir is the home folder or one above it.
func holds(dir, home string) bool {
	is, err := os.Stat(dir)
	if err != nil || home == "" {
		return false
	}
	if to, err := filepath.EvalSymlinks(home); err == nil {
		home = to
	}
	for {
		// The names may differ in their case.
		if info, err := os.Stat(home); err == nil && os.SameFile(is, info) {
			return true
		}
		if home == filepath.Dir(home) {
			return false
		}
		home = filepath.Dir(home)
	}
}

func (s *Store) projectFile(root *os.Root, path string) ([]Server, error) {
	name, err := filepath.Rel(root.Name(), path)
	if err != nil {
		return nil, err
	}
	if _, err := root.Lstat(name); err != nil {
		return nil, err
	}
	// Opening a pipe would else wait for somebody to write to it.
	f, err := root.OpenFile(name, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errors.New("it is a link to nothing")
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, cmp.Or(err, errors.New("it is not a plain file"))
	}
	_, entries, err := parse(f, maxProject)
	if err != nil {
		return nil, err
	}
	return s.servers(projectFormat, path, entries), nil
}
