package connect

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	connectionsName = "connections.json"
	modelsName      = "models.json"
	lockName        = "connections.lock"
)

// file is connections.json as it was read.
type file struct {
	raw     json.RawMessage
	entries []entry
}

type fileFields struct {
	Connections []json.RawMessage `json:"connections"`
}

// entry is one connection in the file. raw has what a newer version wrote
// and this one doesn't know.
type entry struct {
	entryFields

	raw json.RawMessage
	err error // why it can't be used
}

type entryFields struct {
	Name   string `json:"name"`
	API    API    `json:"api"`
	URL    string `json:"url,omitempty"`
	KeyEnv string `json:"key_env,omitempty"`
	// KeyFor is where the stored key may go. After an edit by hand it can
	// be another place than URL, and then the key isn't used.
	KeyFor    string                     `json:"key_for,omitempty"`
	Headers   map[string]string          `json:"headers,omitempty"`
	Extra     json.RawMessage            `json:"extra,omitempty"`
	Reasoning string                     `json:"reasoning,omitempty"`
	Silence   string                     `json:"silence,omitempty"` // as in 5m or 90s
	Limits    map[string]json.RawMessage `json:"limits,omitempty"`
}

// oldAddress is what a Messages connection without an address meant to older
// versions. No connection is made without one now, and an old one gets it written
// out when it is saved.
const oldAddress = "https://api.anthropic.com"

func (f *file) find(name string) (int, error) {
	i := slices.IndexFunc(f.entries, func(e entry) bool { return e.Name == name })
	if i < 0 {
		return 0, fmt.Errorf("there is no connection %q", name)
	}
	return i, nil
}

func (e *entry) connection() (Connection, error) {
	c := Connection{
		Name: e.Name, API: e.API, BaseURL: e.URL, KeyEnv: e.KeyEnv,
		Headers: e.Headers, Extra: e.Extra, Reasoning: e.Reasoning,
	}
	err := e.err
	if err == nil && e.Silence != "" {
		c.Silence, err = time.ParseDuration(e.Silence)
	}
	for id, raw := range e.Limits {
		var l Limits
		if err == nil {
			err = json.Unmarshal(raw, &l)
		}
		if c.Limits == nil {
			c.Limits = map[string]Limits{}
		}
		c.Limits[id] = l
	}
	if err == nil {
		err = c.check()
	}
	if err != nil {
		return Connection{}, fmt.Errorf("the connection %q in %s can't be used: %w", e.Name, connectionsName, err)
	}
	origin, _ := c.origin()
	c.HasKey = e.KeyFor == origin
	return c, nil
}

// set changes all but KeyFor, which says what is stored and not what the
// user wants.
func (e *entry) set(c Connection) error {
	fields := entryFields{
		Name: c.Name, API: c.API, URL: c.BaseURL, KeyEnv: c.KeyEnv, KeyFor: e.KeyFor,
		Headers: c.Headers, Extra: c.Extra, Reasoning: c.Reasoning,
	}
	if c.Silence > 0 {
		fields.Silence = c.Silence.String()
	}
	for id, l := range c.Limits {
		raw, err := merge(e.Limits[id], l)
		if err != nil {
			return err
		}
		if fields.Limits == nil {
			fields.Limits = map[string]json.RawMessage{}
		}
		fields.Limits[id] = raw
	}
	raw, err := merge(e.raw, fields)
	if err != nil {
		return err
	}
	*e = entry{entryFields: fields, raw: raw}
	return nil
}

func (s *Store) read() (*file, error) {
	var f file
	if err := readJSON(filepath.Join(s.home, connectionsName), &f.raw); err != nil {
		return nil, err
	}
	var fields fileFields
	if len(f.raw) > 0 {
		if err := json.Unmarshal(f.raw, &fields); err != nil {
			return nil, fmt.Errorf("%s can't be read: %w", connectionsName, err)
		}
	}
	for _, raw := range fields.Connections {
		e := entry{raw: raw}
		e.err = json.Unmarshal(raw, &e.entryFields)
		if e.URL == "" && e.API == Messages {
			e.URL = oldAddress
		}
		if _, err := f.find(e.Name); err == nil {
			e.err = errors.New("another one has the same name")
		}
		f.entries = append(f.entries, e)
	}
	return &f, nil
}

// change reads the connections, changes them and writes them back, while
// no other program does the same.
func (s *Store) change(do func(*file) error) error {
	return s.locked(func() error {
		f, err := s.read()
		if err != nil {
			return err
		}
		if err := do(f); err != nil {
			return err
		}
		fields := fileFields{Connections: []json.RawMessage{}}
		for _, e := range f.entries {
			fields.Connections = append(fields.Connections, e.raw)
		}
		raw, err := merge(f.raw, fields)
		if err != nil {
			return err
		}
		return writeJSON(filepath.Join(s.home, connectionsName), raw)
	})
}

func (s *Store) locked(do func() error) error {
	if err := os.MkdirAll(s.home, 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(s.home, lockName), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }() // which lets go of it
	for {
		err := unix.Flock(int(lock.Fd()), unix.LOCK_EX)
		if err == nil {
			return do()
		}
		if !errors.Is(err, unix.EINTR) {
			return fmt.Errorf("%s can't be locked: %w", lock.Name(), err)
		}
	}
}

// merge writes v, and after it what old has that v's type doesn't know: a
// newer version may have put it there.
func merge[T any](old json.RawMessage, v T) (json.RawMessage, error) {
	raw, err := marshal(v)
	if err != nil {
		return nil, err
	}
	var unknown map[string]json.RawMessage
	if json.Unmarshal(old, &unknown) != nil {
		return raw, nil //nolint:nilerr // there was nothing, or no object
	}
	for _, f := range reflect.VisibleFields(reflect.TypeFor[T]()) {
		known, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		maps.DeleteFunc(unknown, func(name string, _ json.RawMessage) bool {
			return strings.EqualFold(name, known) // Go reads "URL" as url too
		})
	}
	if len(unknown) == 0 {
		return raw, nil
	}
	rest, err := marshal(unknown)
	if err != nil || string(raw) == "{}" {
		return rest, err
	}
	raw[len(raw)-1] = ',' // {a} and {b} become {a,b}
	return append(raw, rest[1:]...), nil
}

// marshal is json.Marshal without the escapes for HTML: people read these
// files.
func marshal(v any) (json.RawMessage, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	err := enc.Encode(v)
	return bytes.TrimSpace(b.Bytes()), err
}

// readJSON leaves v as it is if there is no such file.
func readJSON(path string, v any) error {
	data, err := os.ReadFile(path) //nolint:gosec // a file of our own in the caller's folder
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("%s can't be read: %w", path, err)
	}
	return nil
}

// writeJSON puts a new file in the old one's place, so that a reader or a
// crash meets one of the two, whole.
func writeJSON(path string, raw json.RawMessage) error {
	var b bytes.Buffer
	if err := json.Indent(&b, raw, "", "  "); err != nil {
		return err
	}
	b.WriteByte('\n')
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*") // 0600
	if err != nil {
		return err
	}
	_, err = f.Write(b.Bytes())
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}
