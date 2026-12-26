package servers

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/afrase/deshi/internal/files"
	"github.com/afrase/deshi/internal/orderedjson"
)

const (
	toolsName = "mcp-tools.json"
	saltName  = "mcp.salt"
	saltSize  = 32
	toolsForm = 2 // of the file; one of another form is made anew. In the first one a server's words may have a key
)

// What is kept at most. Projects come and go, and their servers with them.
const (
	maxLists    = 200
	maxList     = 1 << 20 // bytes of one
	maxAllLists = 8 << 20
)

// Tool is one tool of a server, as the server describes it.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Schema      json.RawMessage `json:"schema,omitempty"` // of its arguments
}

// Tools is what a server said when it was last asked.
type Tools struct {
	About string `json:"about,omitempty"` // its own words on itself
	Tools []Tool `json:"tools"`
}

type toolsFile struct {
	Form  int        `json:"form"`
	Lists []keptList `json:"lists"` // the one that was kept last is the last
}

type keptList struct {
	Source string `json:"source"`
	Name   string `json:"name"`
	Mark   string `json:"mark"`

	Tools
}

func (k keptList) is(source, name string) bool { return k.Source == source && k.Name == name }

// Tools gives for each server what it had when it was last asked, or nil if
// nobody has asked it as it is now. It takes servers as they are in the files,
// before Fill.
func (s *Store) Tools(servers []Server) ([]*Tools, error) {
	found := make([]*Tools, len(servers))
	lists := s.readTools().Lists
	if len(lists) == 0 {
		return found, nil
	}
	for i, server := range servers {
		at := slices.IndexFunc(lists, func(k keptList) bool { return k.is(server.Source, server.Name) })
		if at < 0 {
			continue
		}
		mark, err := s.Mark(server)
		if err != nil {
			return found, err
		}
		if lists[at].Mark == mark {
			found[i] = &lists[at].Tools
		}
	}
	return found, nil
}

// KeepTools keeps what a server has, in place of what it had. It takes the
// server as it is in the file, before Fill. A schema comes back without the
// spaces around its parts, and with its fields in the same order.
func (s *Store) KeepTools(server Server, tools Tools) error {
	if server.Source == "" {
		return fmt.Errorf("the tools of the server %q are not kept: it is of no file", server.Name)
	}
	mark, err := s.Mark(server)
	if err != nil {
		return err
	}
	now := keptList{server.Source, server.Name, mark, tools}
	raw, err := orderedjson.Encode(now)
	if err != nil {
		return err
	}
	if len(raw) > maxList {
		return fmt.Errorf("the tools of the server %q are not kept: their list is larger than %d KB", server.Name, maxList>>10)
	}
	return files.Locked(s.lock(), func() error {
		lists := s.readTools().Lists
		if at := slices.IndexFunc(lists, func(k keptList) bool { return k.is(server.Source, server.Name) }); at >= 0 {
			if old, err := orderedjson.Encode(lists[at]); err == nil && string(old) == string(raw) {
				return nil
			}
			lists = slices.Delete(lists, at, at+1)
		}
		return s.writeTools(append(lists, now))
	})
}

// forget is for a caller that has the lock.
func (s *Store) forget(source, name string) error {
	lists := s.readTools().Lists
	left := slices.DeleteFunc(slices.Clone(lists), func(k keptList) bool { return k.is(source, name) })
	if len(left) == len(lists) {
		return nil
	}
	return s.writeTools(left)
}

// readTools gives nothing for a file that can't be read: the servers can always
// be asked again.
func (s *Store) readTools() toolsFile {
	var f toolsFile
	if files.ReadJSON(filepath.Join(s.home, toolsName), &f) != nil || f.Form != toolsForm {
		return toolsFile{}
	}
	return f
}

// writeTools leaves out what is of a file that is gone, and the oldest of too
// many.
func (s *Store) writeTools(lists []keptList) error {
	var kept []json.RawMessage
	size := 0
	for _, k := range slices.Backward(lists) {
		if _, err := os.Stat(k.Source); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		raw, err := orderedjson.Encode(k)
		if err != nil {
			return err
		}
		if size += len(raw); size > maxAllLists || len(kept) == maxLists {
			break
		}
		kept = append(kept, raw)
	}
	slices.Reverse(kept)
	raw, err := orderedjson.Encode(struct {
		Form  int               `json:"form"`
		Lists []json.RawMessage `json:"lists"`
	}{toolsForm, append([]json.RawMessage{}, kept...)})
	if err != nil {
		return err
	}
	return files.Replace(filepath.Join(s.home, toolsName), append(raw, '\n'))
}

// Mark tells a server from the same one with another command, other arguments or
// another url. It is for a chat's log and the kept lists, which may be shown to
// others. There may be a password in an argument or in a url, and one that
// people made up could be guessed from a plain hash. So a secret of this folder
// is mixed in, which is in a file of its own: without that a mark says nothing,
// and whoever has it can read the servers beside it anyway.
//
// Before Fill nothing of a variable's value gets into it.
func (s *Store) Mark(server Server) (string, error) {
	return s.mark("server", string(server.Kind), server.Command, server.URL, server.Args)
}

// Account is the name for the key store under which a server's tokens are kept.
// It takes a server after Fill or FillURL. Tokens are for one address, so with another one
// there are none, and two projects don't share those of two servers that only
// have the same name. The name can be seen by every program, so of the url it
// has only the host as it is.
func (s *Store) Account(server Server) (string, error) {
	u, err := server.address()
	if err != nil {
		return "", err
	}
	mark, err := s.mark("account", server.URL)
	if err != nil {
		return "", err
	}
	return strings.Join([]string{"mcp", server.Name, u.Scheme + "://" + u.Host, mark}, " "), nil
}

func (s *Store) mark(of ...any) (string, error) {
	salt, err := s.salt()
	if err != nil {
		return "", err
	}
	data, err := orderedjson.Encode(of)
	if err != nil {
		return "", err
	}
	h := hmac.New(sha256.New, salt)
	_, _ = h.Write(data) // a hash takes everything
	return hex.EncodeToString(h.Sum(nil)[:8]), nil
}

// salt gives the folder's secret, and makes it the first time. Without the old
// one all marks are new: the tools are asked for again, and the user has to sign
// in again. The caller doesn't have the lock.
func (s *Store) salt() ([]byte, error) {
	if salt, err := s.readSalt(); salt != nil || err != nil {
		return salt, err
	}
	var salt []byte
	err := files.Locked(s.lock(), func() (err error) {
		if salt, err = s.readSalt(); salt != nil || err != nil { // another was faster
			return err
		}
		salt = make([]byte, saltSize)
		_, _ = rand.Read(salt) // it never fails
		return files.Replace(filepath.Join(s.home, saltName), []byte(hex.EncodeToString(salt)+"\n"))
	})
	return salt, err
}

// readSalt gives nil if there is none, or none that can be used.
func (s *Store) readSalt() ([]byte, error) {
	data, err := os.ReadFile(filepath.Join(s.home, saltName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	salt, err := hex.DecodeString(strings.TrimSpace(string(data)))
	if err != nil || len(salt) != saltSize {
		return nil, nil //nolint:nilerr // a new one is made then
	}
	return salt, nil
}
