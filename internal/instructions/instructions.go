// Package instructions finds the files in which a repository tells an agent
// how to work in it.
package instructions

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

// The most that is read, in bytes.
const (
	MaxFile = 32 << 10
	MaxAll  = 64 << 10
)

// File is an instruction file.
type File struct {
	Path string // absolute, with no link in its folder
	Text string // cut in the middle if it was too long
}

// found is a file that is open.
type found struct {
	*os.File

	size  int64
	limit int // bytes that its text may have
}

// Read gives the AGENTS.md, or else the CLAUDE.md, of each folder from the
// top of the repository down to folder, an absolute path. In no repository
// it looks in folder alone. All texts together have at most limit bytes, and
// never more than MaxAll. The files are there also beside an error, which is
// about those that could not be read.
func Read(folder string, limit int) ([]File, error) {
	folder, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return nil, err
	}
	top := Repository(folder)
	root, err := os.OpenRoot(top) // it opens no link that leads out
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()

	below, err := filepath.Rel(top, folder)
	if err != nil {
		return nil, err
	}
	dirs := []string{below}
	for below != "." {
		below = filepath.Dir(below)
		dirs = append(dirs, below)
	}

	var all []*found
	defer func() {
		for _, f := range all {
			_ = f.Close()
		}
	}()
	var bad []error
	for _, dir := range slices.Backward(dirs) {
		f, err := open(root, dir)
		if err != nil {
			bad = append(bad, err)
		}
		if f != nil {
			all = append(all, f)
		}
	}
	share(all, min(limit, MaxAll))
	var files []File
	for _, f := range all {
		text, err := f.text()
		if err != nil {
			bad = append(bad, err)
		}
		if strings.TrimSpace(text) != "" {
			files = append(files, File{Path: f.Name(), Text: text})
		}
	}
	return files, errors.Join(bad...)
}

// Repository is the nearest folder with a .git in it, which is a file in a
// worktree and in a submodule. Without one it is folder.
func Repository(folder string) string {
	for dir := folder; ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		if dir == filepath.Dir(dir) {
			return folder
		}
	}
}

// open gives the instruction file of a folder. A name that can't be used
// doesn't stand in the way of the next.
func open(root *os.Root, dir string) (*found, error) {
	var bad []error
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		path := filepath.Join(dir, name)
		// Opening a pipe would else wait for somebody to write to it.
		f, err := root.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err == nil {
			info, statErr := f.Stat()
			if statErr == nil && info.Mode().IsRegular() {
				return &found{File: f, size: info.Size()}, errors.Join(bad...)
			}
			_ = f.Close()
			err = cmp.Or(statErr, errors.New("it is not a plain file"))
		}
		bad = append(bad, fmt.Errorf("%s was not read: %w", filepath.Join(root.Name(), path), err))
	}
	return nil, errors.Join(bad...)
}

// share gives each file as much as the others leave it. What a short file
// doesn't need goes to the long ones.
func share(all []*found, limit int) {
	bySize := slices.SortedFunc(slices.Values(all), func(a, b *found) int { return cmp.Compare(a.size, b.size) })
	for i, f := range bySize {
		f.limit = min(MaxFile, limit/(len(bySize)-i))
		if f.size < int64(f.limit) {
			f.limit = int(f.size)
		}
		limit -= f.limit
	}
}

// text is the whole file, or its start and its end with a line between them
// that says what is missing.
func (f *found) text() (string, error) {
	if f.size <= int64(f.limit) {
		data, err := f.part(0, f.size)
		return plain(data), err
	}
	mark := func(left int64) string {
		return fmt.Sprintf("[... %d bytes left out. All of it is in %q ...]\n", left, f.Name())
	}
	half := int64(f.limit-len(mark(f.size))-1) / 2 // 1 for a line end after the start
	if half < 0 {
		return "", fmt.Errorf("%s was not read: there is no room for it", f.Name())
	}
	start, err := f.part(0, half)
	if err != nil {
		return "", err
	}
	end, err := f.part(f.size-half, half)
	if err != nil {
		return "", err
	}

	// Whole lines, where there are any.
	newline := "\n"
	if i := bytes.LastIndexByte(start, '\n'); i >= 0 {
		start, newline = start[:i+1], ""
	}
	if i := bytes.IndexByte(end, '\n'); i < len(end)-1 {
		end = end[i+1:]
	}
	return plain(start) + newline + mark(f.size-int64(len(start)+len(end))) + plain(end), nil
}

func (f *found) part(from, n int64) ([]byte, error) {
	return io.ReadAll(io.NewSectionReader(f, from, n))
}

// plain puts a question mark for what is no text. So it never gets longer.
func plain(data []byte) string {
	return strings.ReplaceAll(strings.ToValidUTF8(string(data), "?"), "\x00", "?")
}
