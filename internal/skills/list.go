package skills

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/afrase/deshi/internal/files"
)

const (
	fileName = "SKILL.md"
	maxFile  = 1 << 20 // bytes
)

// Skill is a folder with instructions for a certain task.
type Skill struct {
	Name        string
	Description string // in one line, with when to use it; or the first line of its text
	Hint        string // argument-hint, what may follow its name
	File        string // its SKILL.md
	Place       Place
	Off         bool   // the user has turned it off
	OnlyUser    bool   // disable-model-invocation: the model isn't told of it
	OnlyModel   bool   // user-invocable: false: /name doesn't load it
	HiddenBy    string // the file of the skill with the same name that comes first; "" if none
	Err         error  // why it can't be used
	Told        string // how the list of a chat with a large window has it: "whole", "short", "name", or "" for not at all
}

// ForUser says whether /name loads it.
func (s Skill) ForUser() bool { return s.counts() && !s.OnlyModel }

// ForModel says whether it belongs in the model's list.
func (s Skill) ForModel() bool { return s.counts() && !s.OnlyUser }

func (s Skill) counts() bool { return s.Err == nil && !s.Off && s.HiddenBy == "" }

// Found is a skill with what is in its file.
type Found struct {
	Skill

	Text  string // without its front matter
	Line  int    // of the file, where Text begins
	State string // another one if the path or anything in the file is another
	Marks Marks
	// Away says that Err may be over soon, and that nobody can say till then what has
	// become of the skill.
	Away bool
}

// List gives all skills for a chat in folder, also those that can't be used: those
// of the places that win first, and in a place by name. It gives the places too,
// as Places does.
//
// The first of two with one name hides the other, also if it is turned off, but not
// if it can't be used. Two ways to one file count once. If nobody knows what the
// user has turned off, the skills are there beside the error and none can be used.
func (s *Store) List(folder string) ([]Found, []Place, error) {
	looked, bad := s.look(folder)
	places := make([]Place, len(looked))
	var all []Found
	seen := map[string]bool{} // the files that the paths of the skills lead to
	for i, p := range looked {
		places[i] = p.Place
		slices.Sort(p.names)
		var here []Found
		for _, name := range p.names {
			skill, leads, ok := p.skill(name)
			if !ok || seen[leads] {
				continue
			}
			seen[leads] = leads != ""
			here = append(here, skill)
		}
		slices.SortStableFunc(here, func(a, b Found) int { return cmp.Compare(a.Name, b.Name) })
		all = append(all, here...)
	}
	first := map[string]string{}
	for i := range all {
		if skill := &all[i]; skill.Err == nil {
			if skill.HiddenBy = first[skill.Name]; skill.HiddenBy == "" {
				first[skill.Name] = skill.File
			}
		}
	}
	off, err := s.off()
	for i := range all {
		skill := &all[i]
		skill.Off = off[skill.Name]
		if err != nil && skill.Err == nil {
			skill.Err, skill.Away = fmt.Errorf("nobody knows if you have turned it off: %w", err), true
		}
	}
	return all, places, errors.Join(bad, err)
}

// skill reads the skill in a folder of the place. It says no if there is none. leads
// is where the path of its file leads, "" if nobody knows.
func (p place) skill(entry string) (skill Found, leads string, ok bool) {
	if strings.HasPrefix(entry, ".") {
		return Found{}, "", false
	}
	folder := filepath.Join(p.Folder, entry)
	skill = Found{Skill: Skill{Name: entry, File: filepath.Join(folder, fileName), Place: p.Place}}
	away := func(err error) (Found, string, bool) {
		skill.Err, skill.Away = fmt.Errorf("it can't be read: %w", reason(err)), true
		return skill, "", true
	}
	info, err := os.Stat(folder)
	switch {
	case isDeadLink(folder), err == nil && isDeadLink(skill.File):
		return away(files.ErrDeadLink)
	case errors.Is(err, fs.ErrNotExist): // it has just been removed
		return Found{}, "", false
	case err != nil:
		return away(err)
	case !info.IsDir():
		return Found{}, "", false
	}
	leads, err = filepath.EvalSymlinks(skill.File)
	if errors.Is(err, fs.ErrNotExist) {
		return Found{}, "", false
	}
	if err != nil {
		return away(err)
	}
	// Else a link in a repository could put the start of any file into the list.
	if filepath.Base(leads) != fileName {
		skill.Err = fmt.Errorf("its %s is a link to a file with another name", fileName)
		return skill, leads, true
	}
	data, wrong, err := readFile(leads)
	if err != nil {
		return away(err)
	}
	if skill.Err = wrong; wrong == nil {
		skill.know(data)
	}
	return skill, leads, true
}

// readFile gives a file, or what is wrong with it for good, or why it can't be read
// now.
func readFile(path string) (data []byte, wrong, err error) {
	// Opening a pipe would else wait for somebody to write to it.
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0) //nolint:gosec // the caller has looked where it is
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("its %s is not a plain file", fileName), nil
	}
	if data, err = io.ReadAll(io.LimitReader(f, maxFile+1)); err != nil {
		return nil, nil, err
	}
	if len(data) > maxFile {
		return nil, fmt.Errorf("its %s is larger than %d MB", fileName, maxFile>>20), nil
	}
	return data, nil, nil
}

// know takes in what the file says.
func (f *Found) know(data []byte) {
	f.State = stateOf(f.File, data)

	text := strings.TrimPrefix(string(data), files.ByteOrder)
	text = strings.ReplaceAll(strings.ToValidUTF8(text, "\uFFFD"), "\x00", "\uFFFD")
	f.Marks = marksIn(text)
	a, err := parse(text)
	f.Text, f.Line, f.Err = a.text, a.line, err
	f.Description, f.Hint, f.OnlyUser, f.OnlyModel = a.description, a.hint, a.onlyUser, a.onlyModel
	switch {
	case a.name != "":
		f.Name = a.name
	case !usable(f.Name) && f.Err == nil:
		f.Err = errors.New("neither its front matter nor its folder has a name that can be used: up to 64 characters, without spaces and /")
	}
}

// Matches compares a complete command result with the version just listed.
func (f *Found) Matches(data string) bool {
	return f.State == stateOf(f.File, []byte(data))
}

func stateOf(file string, data []byte) string {
	sum := sha256.New()
	_, _ = fmt.Fprintf(sum, "%q", file)
	_, _ = sum.Write(data)
	return hex.EncodeToString(sum.Sum(nil)[:8])
}
