package connect

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/afrase/deshi/internal/files"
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
	Name string `json:"name"`
	// API is what older versions used for all models. Nobody was asked whether it
	// is right, so it says nothing of a model. What the user says is in Speaks.
	API     API    `json:"api,omitempty"`
	Speaks  API    `json:"speaks,omitempty"`
	URL     string `json:"url,omitempty"`
	KeyEnv  string `json:"key_env,omitempty"`
	Account string `json:"account,omitempty"`
	// KeyFor is where the stored key may go. After an edit by hand it can
	// be another place than URL, and then the key isn't used.
	KeyFor string `json:"key_for,omitempty"`
	// Rev is a random value that changes when credentials may have changed.
	// It tells other programs when to reread the key. SaveListing compares
	// only lists with the same revision.
	Rev       string                     `json:"rev,omitempty"`
	Headers   map[string]string          `json:"headers,omitempty"`
	Extra     json.RawMessage            `json:"extra,omitempty"` // of older versions, for API
	Extras    map[API]json.RawMessage    `json:"extras,omitempty"`
	Reasoning string                     `json:"reasoning,omitempty"`
	Cache     Cache                      `json:"cache,omitempty"`
	Silence   string                     `json:"silence,omitempty"` // as in 5m or 90s
	Limits    map[string]json.RawMessage `json:"limits,omitempty"`
	Models    map[string]json.RawMessage `json:"models,omitempty"`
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
		Name: e.Name, API: e.Speaks, old: e.API == Messages, BaseURL: e.URL, KeyEnv: e.KeyEnv, Account: e.Account,
		Headers: e.Headers, Extra: e.Extras, Reasoning: e.Reasoning, Cache: e.Cache, rev: e.Rev,
	}
	err := e.err
	if err == nil {
		err = e.API.check()
	}
	if len(e.Extra) > 0 && e.Extras == nil {
		c.Extra = map[API]json.RawMessage{e.API: e.Extra}
	}
	if err == nil && e.Silence != "" {
		c.Silence, err = time.ParseDuration(e.Silence)
	}
	if err == nil {
		c.Limits, err = readEach[Limits](e.Limits)
	}
	if err == nil {
		c.Models, err = readEach[Said](e.Models)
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

func readEach[T any](raws map[string]json.RawMessage) (map[string]T, error) {
	var all map[string]T
	for id, raw := range raws {
		var v T
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		if all == nil {
			all = map[string]T{}
		}
		all[id] = v
	}
	return all, nil
}

// writeEach keeps of old what this version doesn't know.
func writeEach[T any](old map[string]json.RawMessage, all map[string]T) (map[string]json.RawMessage, error) {
	var raws map[string]json.RawMessage
	for id, v := range all {
		raw, err := merge(old[id], v)
		if err != nil {
			return nil, err
		}
		if raws == nil {
			raws = map[string]json.RawMessage{}
		}
		raws[id] = raw
	}
	return raws, nil
}

// set preserves KeyFor and Rev because the store manages both. The API
// that older versions recorded applies only to the original address.
func (e *entry) set(c Connection) error {
	fields := entryFields{
		Name: c.Name, API: e.API, Speaks: c.API, URL: c.BaseURL, KeyEnv: c.KeyEnv, KeyFor: e.KeyFor, Rev: e.Rev, Account: c.Account,
		Headers: c.Headers, Extras: c.Extra, Reasoning: c.Reasoning, Cache: c.Cache,
	}
	if e.URL != "" && (Connection{BaseURL: e.URL}).Address() != c.Address() {
		fields.API = ""
	}
	var err error
	if fields.Limits, err = writeEach(e.Limits, c.Limits); err != nil {
		return err
	}
	if fields.Models, err = writeEach(e.Models, c.Models); err != nil {
		return err
	}
	if c.Silence > 0 {
		fields.Silence = c.Silence.String()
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
	if err := files.ReadJSON(filepath.Join(s.home, connectionsName), &f.raw); err != nil {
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
		return files.WriteJSON(filepath.Join(s.home, connectionsName), raw)
	})
}

func (s *Store) locked(do func() error) error {
	return files.Locked(filepath.Join(s.home, lockName), do)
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
