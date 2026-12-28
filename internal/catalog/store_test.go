package catalog

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// site is a server with the list, and the copy of it.
type site struct {
	*Store

	t        *testing.T
	url      string
	home     string
	requests []*http.Request
	answer   http.HandlerFunc
}

func newSite(t *testing.T) *site {
	t.Helper()
	s := &site{t: t, home: filepath.Join(t.TempDir(), "home"), answer: serveSample}
	var mu sync.Mutex
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock() // a client whose connection was cut asks again at once, over another
		s.requests = append(s.requests, r)
		mu.Unlock()
		s.answer(w, r)
	}))
	t.Cleanup(web.Close)
	s.url = web.URL + "/list.json"
	s.Store = s.open(s.url)
	return s
}

func (s *site) open(address string) *Store {
	s.t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		s.t.Fatal(err)
	}
	u, _ := url.Parse(s.url)
	jar.SetCookies(u, []*http.Cookie{{Name: "who", Value: "baker"}}) //nolint:gosec // it must never be sent
	store, err := New(s.home, address, &http.Client{Jar: jar})
	if err != nil {
		s.t.Fatal(err)
	}
	return store
}

func (s *site) fetch() {
	s.t.Helper()
	if err := s.Fetch(s.t.Context()); err != nil {
		s.t.Fatal(err)
	}
}

// ages makes the copy older, as another program would do it.
func (s *site) ages(d time.Duration) {
	s.t.Helper()
	next := s.current().saved
	next.Asked = next.Asked.Add(-d)
	if err := s.keep(next); err != nil {
		s.t.Fatal(err)
	}
}

func serveSample(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("ETag", `W/"7"`)
	if r.Header.Get("If-None-Match") == `W/"7"` {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, _ = io.WriteString(w, sample)
}

// window is by what a test knows the copy.
func (s *Store) window() int64 {
	l := s.List()
	if l == nil {
		return -1
	}
	return l.At("https://gate.example")("rye-5.6").Limits.Window
}

func TestFetchAndKeep(t *testing.T) {
	s := newSite(t)
	if !s.Old() || s.List() != nil {
		t.Error("before all there is a copy")
	}
	s.fetch()
	if s.Old() || s.window() != 101000 {
		t.Errorf("then it is old: %t, and has the window %d", s.Old(), s.window())
	}
	header := s.requests[0].Header
	header.Del("Accept-Encoding") // of net/http
	if want := (http.Header{"User-Agent": {"deshi"}, "Accept": {"application/json"}}); !reflect.DeepEqual(header, want) {
		t.Errorf("it was asked with %v, not %v", header, want)
	}
	if info, err := os.Stat(s.path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the file is %v, %v", info, err)
	}
	if other := s.open(s.url); other.Old() || other.window() != 101000 {
		t.Error("another program doesn't find it")
	}
	other := s.open(s.url + "2")
	if !other.Old() || other.List() != nil {
		t.Error("it is taken for a copy of another list")
	}
	if err := other.Fetch(t.Context()); err != nil || s.Old() || s.window() != 101000 || other.window() != 101000 {
		t.Errorf("a program with another list takes it away, %v", err)
	}
	s.requests = s.requests[:1]
	if off := s.open(""); off.Old() || off.List() != nil {
		t.Error("it is used although it is turned off")
	}

	// A day later nothing has changed, and only the time is new.
	list := s.List()
	s.ages(25 * time.Hour)
	if !s.Old() || s.List() == list {
		t.Error("what another program wrote isn't read")
	}
	s.fetch()
	if s.Old() || s.window() != 101000 || len(s.requests) != 2 || s.requests[1].Header.Get("If-None-Match") != `W/"7"` {
		t.Errorf("after a 304 it is old: %t, and has the window %d; %d requests", s.Old(), s.window(), len(s.requests))
	}
	s.ages(-time.Hour) // the clock was wrong
	if !s.Old() {
		t.Error("a copy from the future is new")
	}
}

// A server may send it on. The next one isn't told from where, since the address may
// have a token in it.
func TestTheListIsElsewhere(t *testing.T) {
	s := newSite(t)
	s.Store = s.open(s.url + "?token=rye")
	s.answer = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/there" {
			serveSample(w, r)
			return
		}
		http.Redirect(w, r, "/there", http.StatusFound)
	}
	s.fetch()
	if s.window() != 101000 || len(s.requests) != 2 || s.requests[1].Header.Get("Referer") != "" {
		t.Errorf("it has the window %d after %d requests, the last with %v", s.window(), len(s.requests), s.requests[len(s.requests)-1].Header)
	}
}

// Whatever goes wrong, the old copy stays.
func TestAFetchThatFails(t *testing.T) {
	says := func(status int, text string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, text)
		}
	}
	for name, answer := range map[string]http.HandlerFunc{
		"an error":      says(500, sample),
		"a login page":  says(200, "<html>"),
		"nothing in it": says(200, "{}"),
		"a part":        says(200, sample[:len(sample)/2]),
		"another scheme": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://127.0.0.1:1/", http.StatusFound)
		},
		"no secure place": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://gate.invalid/", http.StatusFound)
		},
		"round and round": func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/list.json", http.StatusFound) },
		"far too much": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Encoding", "gzip")
			small := gzip.NewWriter(w)
			_, _ = io.Copy(small, io.LimitReader(spaces{}, maxSize+1))
			_ = small.Close()
		},
		"it hangs up": func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			s.fetch()
			s.ages(48 * time.Hour)
			s.answer = answer
			if err := s.Fetch(t.Context()); err == nil || strings.Contains(err.Error(), "list.json") {
				t.Errorf("the error is %v", err)
			}
			if !s.Old() || s.window() != 101000 {
				t.Errorf("the copy is new: %t, and has the window %d", !s.Old(), s.window())
			}
			if files, err := os.ReadDir(s.home); err != nil || len(files) != 1 {
				t.Errorf("there are the files %v, %v", files, err)
			}
		})
	}
}

// spaces has no end.
type spaces struct{}

func (spaces) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = ' '
	}
	return len(p), nil
}

// A file that somebody has broken is as good as none.
func TestABrokenCopy(t *testing.T) {
	s := newSite(t)
	s.fetch()
	for _, text := range []string{"", "{", "[]", `{"form": 99, "address": "` + s.url + `"}`} {
		if err := os.WriteFile(s.path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if !s.Old() || s.List() != nil {
			t.Errorf("%q is a copy", text)
		}
	}
	s.fetch()
	if s.window() != 101000 || s.requests[1].Header.Get("If-None-Match") != "" {
		t.Error("it wasn't fetched anew")
	}
}

func TestAddresses(t *testing.T) {
	good := []string{"", "https://lists.example/api.json", "http://localhost:8080/x", "http://127.0.0.1/x", "http://[::1]:80/x"}
	for _, address := range slices.Concat(good, []string{
		"http://lists.example/api.json", "ftp://lists.example", "lists.example", "https://", "https://baker:rye@lists.example", "/etc/x", "http://localhost.lists.example", ":",
	}) {
		_, err := New(t.TempDir(), address, http.DefaultClient)
		if (err == nil) != slices.Contains(good, address) {
			t.Errorf("%q: %v", address, err)
		}
		if err != nil && strings.Contains(err.Error(), "rye") {
			t.Errorf("the error has a password in it: %v", err)
		}
	}
}
