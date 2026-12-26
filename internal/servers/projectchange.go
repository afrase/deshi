package servers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"

	"github.com/afrase/deshi/internal/files"
	"github.com/afrase/deshi/internal/orderedjson"
)

// SaveProjectEntry is SaveEntry for the file that Project reads for folder. If
// there is none it makes one, at the top of the repository or else in folder.
//
// Other agents read that file too. So a timeout in entry is in milliseconds, and
// a url without a type gets one: some of them take it for a program else.
func (s *Store) SaveProjectEntry(folder, home, name string, entry json.RawMessage) error {
	server, err := s.checkEntry(projectFormat, name, entry)
	if err != nil {
		return err
	}
	if server.Kind == Remote {
		if entry, err = typed(entry); err != nil {
			return err
		}
	}
	return s.changeProject(folder, home, func(_ string, entries orderedjson.Object) (orderedjson.Object, error) {
		return entries.With(name, entry), nil
	})
}

// typed gives the entry of a Remote server with its type, which it may have.
func typed(entry json.RawMessage) (json.RawMessage, error) {
	o, err := orderedjson.ParseObject(entry)
	if err != nil {
		return nil, err
	}
	if kind, err := text(o, fieldType); err != nil || kind != "" {
		return entry, err
	}
	raw, err := orderedjson.Encode(Remote)
	if err != nil {
		return nil, err
	}
	return orderedjson.Encode(append(orderedjson.Object{{Name: fieldType, Value: raw}}, drop(o, fieldType)...))
}

// RemoveProject is Remove for the file that Project reads for folder. What the
// user has said with TurnProject stays: other worktrees may still have the server.
func (s *Store) RemoveProject(folder, home, name string) error {
	return s.changeProject(folder, home, func(path string, entries orderedjson.Object) (orderedjson.Object, error) {
		return s.without(entries, path, name)
	})
}

// changeProject is change for a project's file. The lock is that of the user's
// own: a repository is no place for one, and other agents wouldn't look at it.
func (s *Store) changeProject(folder, home string, do func(path string, entries orderedjson.Object) (orderedjson.Object, error)) error {
	return files.Locked(s.lock(), func() error {
		f, err := locate(folder, home)
		if err != nil {
			return err
		}
		defer f.close()
		if f.path == "" {
			return fmt.Errorf("%s is no project: your home folder is in it, or it is that folder", folder)
		}
		var whole, entries orderedjson.Object
		var before []byte
		if f.there {
			if whole, entries, before, err = f.read(); err != nil {
				return err
			}
		}
		if entries, err = do(f.path, entries); err != nil {
			return err
		}
		if whole, err = with(whole, fieldAll, entries); err != nil {
			return err
		}
		raw, err := orderedjson.Encode(whole)
		if err != nil {
			return err
		}
		return f.write(raw, before)
	})
}

// indentForm finds the white space before the first field of a file.
var indentForm = regexp.MustCompile(`^\s*\{[ \t]*\r?\n([ \t]+)"`)

// write puts raw into the file's place, or that of the one that it links to. It
// is indented as before was, so that a repository shows a small change.
func (f *projectFile) write(raw json.RawMessage, before []byte) error {
	indent := "  "
	if m := indentForm.FindSubmatch(bytes.TrimPrefix(before, []byte(files.ByteOrder))); m != nil {
		indent = string(m[1])
	}
	var b bytes.Buffer
	if err := json.Indent(&b, raw, "", indent); err != nil {
		return err
	}
	b.WriteByte('\n')
	if b.Len() > maxProject {
		return fmt.Errorf("%s would be larger than %d KB, and not be read any more", f.path, maxProject>>10)
	}
	path := f.path
	var mode fs.FileMode
	if f.there {
		var err error
		if path, err = filepath.EvalSymlinks(path); err != nil {
			return err
		}
	}
	name, err := filepath.Rel(f.root.Name(), path)
	if err != nil {
		return err
	}
	if !filepath.IsLocal(name) {
		return fmt.Errorf("%s can't be changed: %w", f.path, errors.New("it is a link out of the repository"))
	}
	if f.there {
		info, err := f.root.Lstat(name)
		if err != nil {
			return err
		}
		mode = info.Mode().Perm()
	}
	return files.ReplaceIn(f.root, name, b.Bytes(), mode)
}
