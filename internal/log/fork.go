package log

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// halfDone begins the name of a folder that is to become a chat. No list has
// it, and no id looks like it.
const halfDone = ".new-"

// Fork makes a new chat beside the one in dir and gives its folder. It has s
// as its first line, then the lines of the old one after its first and up to
// record at, byte for byte, and then more. The files that those lines name
// come along. As with Create, s gets its version and id here.
//
// The old chat is only read, so another program may work in it meanwhile. A
// crash leaves no half chat, only a folder for RemoveHalfDone.
func Fork(ctx context.Context, dir string, at int64, s Session, more ...Body) (string, error) {
	root := filepath.Dir(dir)
	s.V, s.ID = Version, newID()
	half := filepath.Join(root, halfDone+s.ID)
	if err := os.Mkdir(half, 0o700); err != nil {
		return "", err
	}
	whole := filepath.Join(root, s.ID)
	err := fill(ctx, half, dir, at, s, more)
	if err == nil {
		err = os.Rename(half, whole)
	}
	if err != nil {
		return "", errors.Join(fmt.Errorf("the chat could not be copied: %w", err), os.RemoveAll(half))
	}
	return whole, nil
}

func fill(ctx context.Context, half, dir string, at int64, s Session, more []Body) (err error) {
	l, _, err := begin(half, s)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, l.Close()) }()
	files, err := l.copyLines(filepath.Join(dir, fileName), at)
	if err != nil {
		return err
	}
	for _, name := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := bring(filepath.Join(dir, name), filepath.Join(half, name)); err != nil {
			return err
		}
	}
	for _, b := range more {
		if _, err := l.Append(b); err != nil {
			return err
		}
	}
	return l.f.Sync()
}

// copyLines adds the lines of another log after its first one and up to
// record at. It gives the files they name.
func (l *Log) copyLines(path string, at int64) ([]string, error) {
	from, err := os.Open(path) //nolint:gosec // the caller's own folder of chats
	if err != nil {
		return nil, err
	}
	defer from.Close() //nolint:errcheck // it was only read
	prefix, err := snapshot(from, 0)
	if err != nil {
		return nil, err
	}
	lines := newScanner(prefix)
	first, err := lines.next()
	if err != nil {
		return nil, err
	}
	if v := versionOf(first); v > Version {
		return nil, fmt.Errorf("a newer version wrote it (format %d, this one knows %d)", v, Version)
	}
	start := lines.size
	var files []string
	for lines.n < at {
		r, err := lines.next()
		if err != nil {
			return nil, err
		}
		files = append(files, filesOf(r.Body)...)
	}
	size := lines.size - start
	if _, err := io.CopyN(io.NewOffsetWriter(l.f, l.lines.size), io.NewSectionReader(from, start, size), size); err != nil {
		return nil, err
	}
	l.lines = counter{n: lines.n, size: l.lines.size + size, calls: lines.calls}
	slices.Sort(files)
	return slices.Compact(files), nil // two records may name one image
}

// filesOf gives the files in the chat's folder that a record names. The log
// lies where the model's commands may write, so a name that leads elsewhere
// is none.
func filesOf(b Body) []string {
	var names []string
	switch b := b.(type) {
	case Command:
		names = append(names, b.Out)
	case Input:
		names = imageFiles(b.Images)
	case Compact:
		names = imageFiles(b.Images)
	case Result:
		names = append(append(imageFiles(b.Images), b.Named...), b.Out)
	default:
	}
	var files []string
	for _, name := range names {
		if dir := filepath.Dir(name); filepath.IsLocal(name) && (dir == "out" || dir == "img") {
			files = append(files, name)
		}
	}
	return files
}

func imageFiles(images []Image) []string {
	names := make([]string, len(images))
	for i, image := range images {
		names[i] = image.File
	}
	return names
}

// bring links a file, or copies it where links don't work. A new output file
// is never opened over an old one, so a link is as good as a copy. One that is
// gone is missing in the old chat too.
func bring(from, to string) error {
	info, err := os.Lstat(from)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !info.Mode().IsRegular() {
		return nil
	}
	if err != nil {
		return err
	}
	if os.Link(from, to) == nil {
		return nil
	}
	return duplicate(from, to, info.Size()) // a command may still write to it
}

func duplicate(from, to string, size int64) error {
	in, err := os.Open(from) //nolint:gosec // filesOf has checked the name
	if err != nil {
		return err
	}
	defer in.Close() //nolint:errcheck // it was only read
	//nolint:gosec // the same
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, io.LimitReader(in, size))
	return errors.Join(err, out.Close())
}

// RemoveHalfDone removes what a crash in Fork left in root, if it is older
// than age. A younger one may still be in the making.
func RemoveHalfDone(root string, age time.Duration) error {
	entries, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	errs := []error{err}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), halfDone) {
			continue
		}
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > age {
			errs = append(errs, os.RemoveAll(filepath.Join(root, e.Name())))
		}
	}
	return errors.Join(errs...)
}
