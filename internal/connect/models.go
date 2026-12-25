package connect

import (
	"encoding/json"
	"maps"
	"path/filepath"
	"slices"
)

// savedModels is what a server answered when it was last asked, by
// connection in models.json.
type savedModels struct {
	From   string       `json:"from"` // the API and the address that were asked
	Models []savedModel `json:"models"`
}

type savedModel struct {
	ID       string   `json:"id"`
	Name     string   `json:"name,omitempty"`
	Window   int64    `json:"window,omitempty"`
	Output   int64    `json:"output,omitempty"`
	Adaptive *bool    `json:"adaptive,omitempty"`
	Efforts  []string `json:"efforts,omitzero"` // an empty list is an answer too
}

func (c Connection) asked() string { return string(c.API) + " " + c.Address() }

// Models gives the models that c's server named when it was last asked, and
// after them those the user typed. A limit the user typed wins over the
// server's. In a window that the user typed the server's longest reply is no
// more than a quarter of it.
func (s *Store) Models(c Connection) ([]Model, error) {
	lists, err := s.readModels()
	if err != nil {
		return nil, err
	}
	var saved savedModels
	if raw, ok := lists[c.Name]; ok {
		if err := json.Unmarshal(raw, &saved); err != nil {
			return nil, err
		}
	}
	var models []Model
	typed := maps.Clone(c.Limits)
	if saved.From == c.asked() { // else it is another server's list
		for _, m := range saved.Models {
			// Older versions left a no out. The servers that said it have
			// always listed efforts too.
			if m.Adaptive == nil && m.Efforts != nil {
				m.Adaptive = new(bool)
			}
			limits := Limits{Window: m.Window, Output: m.Output}
			if l := typed[m.ID]; l.Window > 0 {
				limits.Window = l.Window
				// The server's longest reply was for its own window. In a smaller
				// one it could leave no room for the chat.
				limits.Output = min(limits.Output, l.Window/4)
			}
			if l := typed[m.ID]; l.Output > 0 {
				limits.Output = l.Output
			}
			delete(typed, m.ID)
			models = append(models, Model{ID: m.ID, Name: m.Name, Limits: limits, Adaptive: m.Adaptive, Efforts: m.Efforts})
		}
	}
	for _, id := range slices.Sorted(maps.Keys(typed)) {
		models = append(models, Model{ID: id, Limits: typed[id]})
	}
	return models, nil
}

// SaveModels keeps what c's server answered, in place of the list before.
func (s *Store) SaveModels(c Connection, models []Model) error {
	saved := savedModels{From: c.asked(), Models: []savedModel{}}
	for _, m := range models {
		saved.Models = append(saved.Models, savedModel{
			ID: m.ID, Name: m.Name, Window: m.Limits.Window, Output: m.Limits.Output,
			Adaptive: m.Adaptive, Efforts: m.Efforts,
		})
	}
	raw, err := marshal(saved)
	if err != nil {
		return err
	}
	return s.locked(func() error {
		lists, err := s.readModels()
		if err != nil {
			return err
		}
		lists[c.Name] = raw
		return s.writeModels(lists)
	})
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
	err := readJSON(filepath.Join(s.home, modelsName), &lists)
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
	return writeJSON(filepath.Join(s.home, modelsName), raw)
}
