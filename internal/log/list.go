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
	Title            string // the start of the first message, as far as ReadInfo looks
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
		if strings.HasPrefix(e.Name(), halfDone) {
			continue
		}
		info, ok := ReadInfo(filepath.Join(root, e.Name()))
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

// ReadInfo gives what a list shows of the chat in dir, or false if there is
// no readable one. It reads only as far as the first whole reply. So a first
// message that was stopped and taken back gives the title to the next one,
// but one that is taken back later keeps it.
func ReadInfo(dir string) (Info, bool) {
	f, err := os.Open(filepath.Join(dir, fileName)) //nolint:gosec // a chat in the folder that was given
	if err != nil {
		return Info{}, false
	}
	defer f.Close() //nolint:errcheck // it was only read
	stat, err := f.Stat()
	if err != nil {
		return Info{}, false
	}
	prefix, err := snapshot(f, 0)
	if err != nil {
		return Info{}, false
	}
	lines := newScanner(prefix)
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
	titles := []string{"", ""} // after each record; the place 0 is none
	for {
		r, err := lines.next()
		if err != nil {
			return info, true // what is known so far is enough for a list
		}
		switch b := r.Body.(type) {
		case Input:
			if info.Title == "" {
				info.Title = Title(b.Text)
			}
		case Rewind:
			info.Title = titles[b.To]
		case Reply:
			if info.Title != "" && !b.Cut {
				return info, true
			}
		default:
		}
		titles = append(titles, info.Title)
	}
}

// Title gives the start of a text, on one line, to name what it is of.
func Title(text string) string {
	runes := []rune(strings.Join(strings.Fields(text), " "))
	return string(runes[:min(len(runes), titleLength)])
}
