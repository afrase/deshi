package catalog

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/afrase/deshi/internal/connect"
)

const (
	// form is raised when other things are kept of the list, or in another way.
	form    = 1
	maxAge  = 24 * time.Hour
	maxSize = 32 << 20 // of the list as it is read; it had 7 MB in 2026
	maxTag  = 200
)

// Store is the copy in one folder. Any number of programs may use the same
// folder, and each may replace the copy of the list that it uses.
type Store struct {
	path, address string // no address: there is no list, not even a kept one
	client        http.Client

	mu   sync.Mutex
	info os.FileInfo // of the file that was read last
	kept *kept       // nil: it is of no use
}

type kept struct {
	saved

	list *List
}

// saved is the file.
type saved struct {
	Form      int                      `json:"form"`
	Address   string                   `json:"address"` // that it was fetched from
	Tag       string                   `json:"etag,omitempty"`
	Asked     time.Time                `json:"asked"`
	Providers map[string]savedProvider `json:"providers"`
}

// New gives the copy in home of the list at address. "" is for none.
func New(home, address string, client *http.Client) (*Store, error) {
	s := &Store{path: filepath.Join(home, fileName(address)), address: address, client: *client}
	s.client.Jar = nil // the client is the host's, and nothing of it is for that server
	s.client.CheckRedirect = checkRedirect
	if address == "" {
		return s, nil
	}
	u, err := url.Parse(address)
	if err != nil {
		return nil, errors.New("the address of the public list of models can't be read")
	}
	if err := check(u); err != nil {
		return nil, fmt.Errorf("the public list of models: %w", err)
	}
	return s, nil
}

// fileName gives each list a file of its own, so that two programs with different ones
// don't take each other's away.
func fileName(address string) string {
	sum := sha256.Sum256([]byte(address))
	return fmt.Sprintf("catalog-%x.json", sum[:4])
}

func check(u *url.URL) error {
	switch {
	case u.Hostname() == "" || u.Scheme != "https" && (u.Scheme != "http" || !loopback(u)):
		return errors.New("the address has to begin with https:// and a host")
	case u.User != nil:
		return errors.New("the address can't have a user or a password in it")
	default:
		return nil
	}
}

func checkRedirect(req *http.Request, via []*http.Request) error {
	req.Header.Del("Referer") // the address may have a token in it, and that is not for the next server
	if err := check(req.URL); err != nil {
		return err
	}
	if req.URL.Scheme != via[0].URL.Scheme || len(via) >= 5 {
		return errors.New("it is sent on to another scheme or too often")
	}
	return nil
}

// List gives the kept copy, however old it is, or nil if there is none. It asks
// nobody.
func (s *Store) List() *List {
	if k := s.current(); k != nil {
		return k.list
	}
	return nil
}

// Old says whether the copy is missing or it is time to ask for a new one.
func (s *Store) Old() bool {
	if s.address == "" {
		return false
	}
	k := s.current()
	if k == nil {
		return true
	}
	age := time.Since(k.Asked)
	return age < 0 || age > maxAge // the clock may have been wrong
}

// current reads the file again if another one is in its place. One that can't be
// used is as good as none.
func (s *Store) current() *kept {
	if s.address == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	info, err := os.Stat(s.path)
	if err != nil {
		s.info, s.kept = nil, nil
		return nil
	}
	if s.info != nil && os.SameFile(s.info, info) && s.info.ModTime().Equal(info.ModTime()) && s.info.Size() == info.Size() {
		return s.kept
	}
	s.info, s.kept = info, nil
	data, err := os.ReadFile(s.path)
	if err != nil {
		s.info = nil
		return nil
	}
	var file saved
	if json.Unmarshal(data, &file) == nil && file.Form == form && file.Address == s.address {
		s.kept = &kept{file, newList(file.Providers)}
	}
	return s.kept
}

// Fetch asks for the list and keeps it. If it hasn't changed only the time is new. After
// an error the copy stays as it was. The request says nothing but the
// program's name and which copy is there.
func (s *Store) Fetch(ctx context.Context) error {
	old := s.current()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.address, http.NoBody)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "deshi")
	req.Header.Set("Accept", "application/json")
	if old != nil && old.Tag != "" {
		req.Header.Set("If-None-Match", old.Tag)
	}
	resp, err := s.client.Do(req)
	if e, ok := errors.AsType[*url.Error](err); ok {
		return e.Err // without the address, which is the user's own
	}
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }() // all of it was read, or it is of no use
	next := saved{Form: form, Address: s.address, Tag: resp.Header.Get("ETag"), Asked: time.Now().UTC()}
	switch {
	case resp.StatusCode == http.StatusNotModified && old != nil:
		next.Tag, next.Providers = old.Tag, old.Providers
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("the server answered %d", resp.StatusCode)
	default:
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxSize+1))
		if err != nil {
			return err
		}
		if len(data) > maxSize {
			return fmt.Errorf("it is larger than %d bytes", maxSize)
		}
		if next.Providers, err = reduce(data); err != nil {
			return err
		}
	}
	if len(next.Tag) > maxTag {
		next.Tag = ""
	}
	return s.keep(next)
}

func (s *Store) keep(next saved) error {
	data, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	return connect.Replace(s.path, append(data, '\n'))
}
