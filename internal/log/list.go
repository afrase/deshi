package log

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Info is what a list of chats shows.
type Info struct {
	ID, Folder       string
	Title            string // the start of the first message
	Created, Updated time.Time
	From             string // the chat it was forked from
}

const titleLength = 100 // characters

// List gives the chats in root that work in folder, or all for "", the
// newest first. A folder that holds no readable chat is left out, so that
// one bad chat hides no other.
func List(root, folder string) ([]Info, error) {
	entries, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var infos []Info
	for _, e := range entries {
		info, ok := readInfo(filepath.Join(root, e.Name(), fileName))
		if ok && (folder == "" || info.Folder == folder) {
			infos = append(infos, info)
		}
	}
	slices.SortFunc(infos, func(a, b Info) int {
		if c := b.Updated.Compare(a.Updated); c != 0 {
			return c
		}
		return strings.Compare(b.ID, a.ID)
	})
	return infos, nil
}

// readInfo reads only as far as the first message.
func readInfo(path string) (Info, bool) {
	f, err := os.Open(path) //nolint:gosec // a chat in the folder that was given
	if err != nil {
		return Info{}, false
	}
	defer f.Close() //nolint:errcheck // it was only read
	stat, err := f.Stat()
	if err != nil {
		return Info{}, false
	}
	lines := newScanner(f)
	first, err := lines.next()
	if err != nil {
		return Info{}, false
	}
	s, ok := first.Body.(Session)
	if !ok {
		return Info{}, false
	}
	info := Info{ID: s.ID, Folder: s.Folder, Created: first.Time, Updated: stat.ModTime()}
	if s.From != nil {
		info.From = s.From.ID
	}
	for info.Title == "" {
		r, err := lines.next()
		if err != nil {
			break // what is known so far is enough for a list
		}
		if in, ok := r.Body.(Input); ok {
			info.Title = title(in.Text)
		}
	}
	return info, true
}

func title(text string) string {
	runes := []rune(strings.Join(strings.Fields(text), " "))
	return string(runes[:min(len(runes), titleLength)])
}
