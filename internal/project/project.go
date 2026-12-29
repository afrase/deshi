// Package project says how far a project reaches around a folder. It runs no git.
package project

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// Repository is the nearest folder with a .git in it, which is a file in a
// worktree and in a submodule. Without one it is folder.
func Repository(folder string) string {
	top, _ := FindRepository(folder)
	return top
}

// FindRepository also says whether there was a .git at all.
func FindRepository(folder string) (string, bool) {
	for dir := folder; ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir, true
		}
		if dir == filepath.Dir(dir) {
			return folder, false
		}
	}
}

// Holds says whether dir is the home folder or one above it.
func Holds(dir, home string) bool {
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

// MainWorktree gives the top of the main worktree for that of another one, or
// the repository's own folder if it is bare. For everything else it is top. It
// takes nobody's word for it: the repository has to know the worktree too.
func MainWorktree(top string) string {
	link := filepath.Join(top, ".git")
	line, err := pathIn(link, "gitdir: ")
	if err != nil {
		return top
	}
	own := from(top, line)
	back, err := pathIn(filepath.Join(own, "gitdir"), "")
	if err != nil {
		return top
	}
	is, err := os.Stat(link)
	if err != nil {
		return top
	}
	if info, err := os.Stat(from(own, back)); err != nil || !os.SameFile(is, info) {
		return top
	}
	common, err := pathIn(filepath.Join(own, "commondir"), "")
	if err != nil {
		return top
	}
	repository, err := filepath.EvalSymlinks(from(own, common))
	if err != nil {
		return top
	}
	if filepath.Base(repository) == ".git" {
		return filepath.Dir(repository)
	}
	return repository
}

// RepositoryAway says why the repository of a worktree can't be reached, as on a disk
// that is away. Else it is nil, also if that one knows nothing of the worktree.
func RepositoryAway(top string) error {
	line, _ := pathIn(filepath.Join(top, ".git"), "gitdir: ") // most folders have no such file
	all := filepath.Dir(from(top, line))
	if line == "" || filepath.Base(all) != "worktrees" { // as that of a submodule
		return nil
	}
	if _, err := os.Stat(filepath.Dir(all)); err != nil {
		return fmt.Errorf("the repository of this worktree can't be reached: %w", err)
	}
	return nil
}

// from gives a path that may be meant from a folder.
func from(folder, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(folder, path)
}

// pathIn reads a file of git that has nothing but a path after prefix.
func pathIn(path, prefix string) (string, error) {
	const most = 8 << 10
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0) //nolint:gosec // it is only read as a path
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return "", errors.New("it is not a plain file")
	}
	data, err := io.ReadAll(io.LimitReader(f, most))
	if err != nil {
		return "", err
	}
	line, ok := strings.CutPrefix(strings.TrimRight(string(data), "\r\n"), prefix)
	if !ok || line == "" {
		return "", errors.New("it has no path")
	}
	return line, nil
}
