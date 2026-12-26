package servers

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"

	"github.com/afrase/deshi/internal/instructions"
	"github.com/afrase/deshi/internal/orderedjson"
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
// nothing. What the user has said with TurnProject comes before "enabled". If
// that can't be read there is an error, and the servers are there with the same
// one: one that was turned off must not start.
//
// The file is somebody else's: a server in it is a program that they chose. Ask
// the user before one is started.
func (s *Store) Project(folder, home string) ([]Server, error) {
	f, err := locate(folder, home)
	if err != nil {
		return nil, err
	}
	defer f.close()
	if !f.there {
		return nil, nil
	}
	_, entries, _, err := f.read()
	if err != nil {
		return nil, err
	}
	servers := s.servers(projectFormat, f.path, entries)
	if len(servers) == 0 {
		return nil, nil
	}
	return servers, s.choose(f.key(), servers)
}

// projectFile is the .mcp.json that counts for a folder.
type projectFile struct {
	root  *os.Root // the top of the repository; it opens no link that leads out
	path  string   // where a new one belongs if it isn't there; "" is nowhere
	there bool
}

func (f *projectFile) close() { _ = f.root.Close() }

// locate finds the file for folder as Project says it. The caller closes it.
func locate(folder, home string) (*projectFile, error) {
	if !filepath.IsAbs(folder) {
		return nil, fmt.Errorf("the folder %q is not an absolute path", folder)
	}
	folder, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return nil, err
	}
	top := instructions.Repository(folder)
	root, err := os.OpenRoot(top)
	if err != nil {
		return nil, err
	}
	f := &projectFile{root: root}
	for dir := folder; !holds(dir, home); dir = filepath.Dir(dir) {
		f.path = filepath.Join(dir, projectName)
		_, err := os.Lstat(f.path)
		if err == nil {
			f.there = true
			return f, nil
		}
		// One that can't be used hides those above it, as it would if it could.
		if !errors.Is(err, fs.ErrNotExist) {
			f.close()
			return nil, fmt.Errorf("%s can't be read: %w", f.path, err)
		}
		if dir == top || dir == filepath.Dir(dir) {
			return f, nil
		}
	}
	// The top is the home folder or above it, where a file counts for nobody.
	f.path = ""
	if !holds(folder, home) {
		f.path = filepath.Join(folder, projectName)
	}
	return f, nil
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

// read gives the object in the file, the servers in that, and the text.
func (f *projectFile) read() (whole, entries orderedjson.Object, text []byte, err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("%s can't be read: %w", f.path, err)
		}
	}()
	name, err := filepath.Rel(f.root.Name(), f.path)
	if err != nil {
		return nil, nil, nil, err
	}
	// Opening a pipe would else wait for somebody to write to it.
	file, err := f.root.OpenFile(name, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil, errDeadLink
	}
	if err != nil {
		return nil, nil, nil, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, nil, nil, cmp.Or(err, errors.New("it is not a plain file"))
	}
	var read bytes.Buffer
	whole, entries, err = parse(io.TeeReader(file, &read), maxProject)
	return whole, entries, read.Bytes(), err
}
