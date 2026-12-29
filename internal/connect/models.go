package connect

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/afrase/deshi/internal/files"
)

// Listing is what is known of a server: what it said when it was last asked for
// its models, and what it has named since.
type Listing struct {
	// Root is what stands between the address and the paths of the APIs, as
	// "/v1" or "". nil: nobody knows it yet.
	Root   *string
	Key    KeyForm // that the server took, or else the likely one
	Models []Model
	Found  map[string]map[API]Found // by model id
	// Public gives what a public list says of a model, by its id. nil: there is none.
	Public func(id string) Public
	Usual  []string // the efforts that most models of that list take
}

// KeyForm is the header in which a key is sent.
type KeyForm string

// The two forms.
const (
	KeyBearer KeyForm = "bearer"    // Authorization: Bearer KEY
	KeyHeader KeyForm = "x-api-key" // X-Api-Key: KEY
)

// Found is what a server has said of a model in its refusals. It is only what
// it named, or a field that it spoke of and that proved to be the reason: any other
// guess doesn't last.
type Found struct {
	No       bool     `json:"no,omitempty"`        // it doesn't take the model over this API
	Efforts  []string `json:"efforts,omitempty"`   // that it takes
	Refused  []string `json:"refused,omitempty"`   // efforts that it doesn't
	NoEffort bool     `json:"no_effort,omitempty"` // it knows no field for an effort
	Without  []string `json:"without,omitempty"`   // fields that it doesn't know
	Output   int64    `json:"output,omitempty"`    // tokens in the longest reply that it named
	Asked    int64    `json:"asked,omitempty"`     // those that it took last, after more or fewer: nobody has named them
}

// Add takes in what a later refusal said.
func (f Found) Add(more Found) Found {
	if more.Efforts != nil {
		f.Efforts = more.Efforts
	}
	f.No = f.No || more.No
	f.Output, f.Asked = cmp.Or(more.Output, f.Output), cmp.Or(more.Asked, f.Asked)
	f.Refused = union(f.Refused, more.Refused)
	f.Without = union(f.Without, more.Without)
	f.NoEffort = f.NoEffort || more.NoEffort
	return f
}

func union(all, more []string) []string {
	all = slices.Clone(all)
	for _, s := range more {
		if !slices.Contains(all, s) {
			all = append(all, s)
		}
	}
	return all
}

// savedModels is a Listing in models.json, where it stands by connection.
type savedModels struct {
	From   string                   `json:"from"` // the address that was asked
	Root   *string                  `json:"root,omitempty"`
	Key    KeyForm                  `json:"key_as,omitempty"`
	Models []savedModel             `json:"models"`
	Found  map[string]map[API]Found `json:"found,omitempty"`
}

type savedModel struct {
	ID       string   `json:"id"`
	Name     string   `json:"name,omitempty"`
	Window   int64    `json:"window,omitempty"`
	Output   int64    `json:"output,omitempty"`
	APIs     []API    `json:"apis,omitempty"`
	Adaptive *bool    `json:"adaptive,omitempty"`
	Efforts  []string `json:"efforts,omitzero"` // an empty list is an answer too
	Prices   *Prices  `json:"prices,omitempty"`
}

// Listing gives what c's server said when it was last asked, and after its
// models those the user typed. A limit the user typed wins over the server's. In
// a window that the user typed the server's longest reply is no more than a
// quarter of it.
func (s *Store) Listing(c Connection) (Listing, error) {
	saved, err := s.saved(c)
	if err != nil {
		return Listing{}, err
	}
	l := Listing{Root: saved.Root, Key: saved.Key, Found: saved.Found}
	if c.old && l.Root == nil { // older versions had no other
		l.Root = new("/v1")
	}
	if l.Key == "" {
		l.Key = KeyBearer
		if c.overMessages() {
			l.Key = KeyHeader
		}
	}
	typed := maps.Clone(c.Limits)
	for id := range c.Models {
		if _, ok := typed[id]; !ok {
			if typed == nil {
				typed = map[string]Limits{}
			}
			typed[id] = Limits{}
		}
	}
	for _, m := range saved.Models {
		l.Models = append(l.Models, Model{
			ID: m.ID, Name: m.Name, Limits: m.limits(typed[m.ID]), APIs: m.APIs, Adaptive: m.Adaptive, Efforts: m.Efforts, Prices: m.Prices,
		})
		delete(typed, m.ID)
	}
	for _, id := range slices.Sorted(maps.Keys(typed)) {
		l.Models = append(l.Models, Model{ID: id, Limits: typed[id]})
	}
	return l, nil
}

func (m savedModel) limits(typed Limits) Limits {
	limits := Limits{Window: cmp.Or(typed.Window, m.Window), Output: m.Output}
	if typed.Window > 0 {
		// The server's longest reply was for its own window. In a smaller one it
		// could leave no room for the chat.
		limits.Output = min(m.Output, typed.Window/4)
	}
	limits.Output = cmp.Or(typed.Output, limits.Output)
	return limits
}

// SaveListing keeps what c's server answered, in place of all that was known of
// it. It is an error if the connection has another address by now.
func (s *Store) SaveListing(c Connection, l Listing) error {
	saved := savedModels{From: c.Address(), Root: l.Root, Key: l.Key, Models: []savedModel{}}
	for _, m := range l.Models {
		saved.Models = append(saved.Models, savedModel{
			ID: m.ID, Name: m.Name, Window: m.Limits.Window, Output: m.Limits.Output,
			APIs: m.APIs, Adaptive: m.Adaptive, Efforts: m.Efforts, Prices: m.Prices,
		})
	}
	return s.locked(func() error {
		if current, err := s.current(c); err != nil {
			return err
		} else if !current {
			return fmt.Errorf("the connection %q was changed or deleted meanwhile", c.Name)
		}
		return s.save(c, saved)
	})
}

// Reached keeps how c's server wants to be asked, now that it has answered so.
func (s *Store) Reached(c Connection, key KeyForm, root string) error {
	return s.add(c, func(saved *savedModels) { saved.Key, saved.Root = key, &root })
}

// Learn adds what c's server said of a model in a refusal.
func (s *Store) Learn(c Connection, model string, api API, found Found) error {
	return s.add(c, func(saved *savedModels) {
		if saved.Found == nil {
			saved.Found = map[string]map[API]Found{}
		}
		if saved.Found[model] == nil {
			saved.Found[model] = map[API]Found{}
		}
		saved.Found[model][api] = saved.Found[model][api].Add(found)
	})
}

// Moved keeps that c's server took a model over one API after it had refused it
// over others.
func (s *Store) Moved(c Connection, model string, from []API, to API) error {
	return s.add(c, func(saved *savedModels) {
		if saved.Found == nil {
			saved.Found = map[string]map[API]Found{}
		}
		if saved.Found[model] == nil {
			saved.Found[model] = map[API]Found{}
		}
		all := saved.Found[model]
		for _, api := range append(slices.Clip(from), to) {
			found := all[api]
			found.No = api != to
			all[api] = found
		}
	})
}

// add does nothing if the connection has another address by now: a turn goes on with
// the one that it began with, and what it learns there would take the place of what
// is known of the new one.
func (s *Store) add(c Connection, more func(*savedModels)) error {
	return s.locked(func() error {
		if current, err := s.current(c); err != nil || !current {
			return err
		}
		saved, err := s.saved(c)
		if err != nil {
			return err
		}
		if saved.From == "" {
			saved.From, saved.Models = c.Address(), []savedModel{}
		}
		more(&saved)
		return s.save(c, saved)
	})
}

// current says whether c still has the address that is in the file.
func (s *Store) current(c Connection) (bool, error) {
	f, err := s.read()
	if err != nil {
		return false, err
	}
	i, err := f.find(c.Name)
	return err == nil && Connection{BaseURL: f.entries[i].URL}.Address() == c.Address(), nil
}

// saved gives what is kept for c, or nothing if that is of another address.
func (s *Store) saved(c Connection) (savedModels, error) {
	lists, err := s.readModels()
	if err != nil {
		return savedModels{}, err
	}
	var saved savedModels
	if raw, ok := lists[c.Name]; ok {
		if err := json.Unmarshal(raw, &saved); err != nil {
			return savedModels{}, err
		}
	}
	// Older versions had the API in front of the address, always the same one.
	from, old := strings.CutPrefix(saved.From, string(Messages)+" ")
	if from != c.Address() {
		return savedModels{}, nil
	}
	if old {
		saved.From = from
		for i, m := range saved.Models {
			if m.Adaptive == nil && m.Efforts != nil { // they left a no out, but only beside efforts
				saved.Models[i].Adaptive = new(bool)
			}
			if m.Adaptive != nil && *m.Adaptive || len(m.Efforts) > 0 { // which they read only in Anthropic's terms
				saved.Models[i].APIs = []API{Messages}
			}
		}
	}
	return saved, nil
}

// save is for a caller that has the lock.
func (s *Store) save(c Connection, saved savedModels) error {
	raw, err := marshal(saved)
	if err != nil {
		return err
	}
	lists, err := s.readModels()
	if err != nil {
		return err
	}
	lists[c.Name] = raw
	return s.writeModels(lists)
}

// dropModels is for a caller that has the lock.
func (s *Store) dropModels(name string) error {
	lists, err := s.readModels()
	if err != nil {
		return err
	}
	if _, ok := lists[name]; !ok {
		return nil
	}
	delete(lists, name)
	return s.writeModels(lists)
}

func (s *Store) readModels() (map[string]json.RawMessage, error) {
	var lists map[string]json.RawMessage
	err := files.ReadJSON(filepath.Join(s.home, modelsName), &lists)
	if lists == nil {
		lists = map[string]json.RawMessage{}
	}
	return lists, err
}

func (s *Store) writeModels(lists map[string]json.RawMessage) error {
	raw, err := marshal(lists)
	if err != nil {
		return err
	}
	return files.WriteJSON(filepath.Join(s.home, modelsName), raw)
}
