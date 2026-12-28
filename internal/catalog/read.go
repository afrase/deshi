package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/afrase/deshi/internal/connect"
)

// savedProvider is what is kept of a provider.
type savedProvider struct {
	URL    string           `json:"url,omitempty"`
	Models map[string]entry `json:"models"`
}

// entry is what is kept of a model.
type entry struct {
	Prices  *connect.Prices `json:"prices,omitempty"`
	Maker   string          `json:"maker,omitempty"`   // the provider that makes it
	Renamed bool            `json:"renamed,omitempty"` // the maker has it under another id, or it makes only what this was made from
	Efforts []string        `json:"efforts,omitzero"`  // nil: not said; empty: it takes none
	Window  int64           `json:"window,omitempty"`
	Output  int64           `json:"output,omitempty"`
	API     connect.API     `json:"api,omitempty"`
	Since   string          `json:"since,omitempty"` // the day it came out, as 2026-12-21
}

func (e entry) public() connect.Public {
	return connect.Public{Prices: e.Prices, API: e.API, Efforts: e.Efforts, Limits: connect.Limits{Window: e.Window, Output: e.Output}}
}

// The list comes from outside, so what is taken from it has bounds. Smaller sizes
// are taken for a mistake, as those that a server says.
const (
	maxModels   = 50_000 // of all providers; there were 11,000 in 2026
	maxID       = 200
	maxEfforts  = 16
	leastWindow = 8_000
	leastOutput = 1_000
	mostTokens  = 1_000_000_000
)

// effortForm is a short plain word.
var effortForm = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,19}$`)

var dayForm = regexp.MustCompile(`^\d{4}-\d\d-\d\d$`)

// listed is a model in the list. The types of its fields are checked one by one, since
// one odd value is no reason to do without the others.
type listed struct {
	Cost      json.RawMessage
	Reasoning any
	Options   []struct {
		Type   string
		Values []any
	} `json:"reasoning_options"`
	Limit     struct{ Context, Input, Output any }
	Canonical string                      `json:"canonical_model_id"` // MAKER/MODEL
	Released  any                         `json:"release_date"`
	Provider  struct{ NPM, Shape string } // where it differs from the provider's
}

// reduce takes from the list what is used of it. What has another form is passed
// over.
func reduce(data []byte) (map[string]savedProvider, error) {
	providers, count := map[string]savedProvider{}, 0
	err := members(data, func(id string, raw json.RawMessage) error {
		var p struct {
			API, NPM string
			Models   json.RawMessage
		}
		_ = json.Unmarshal(raw, &p) // what doesn't fit is not said
		if id == "" || len(id) > maxID || len(p.API) > maxID {
			return nil
		}
		saved := savedProvider{URL: p.API, Models: map[string]entry{}}
		_ = members(p.Models, func(id string, raw json.RawMessage) error {
			if count++; count > maxModels {
				return errTooMany
			}
			var m listed
			if err := json.Unmarshal(raw, &m); id != "" && len(id) <= maxID && !isNoObject(err) {
				saved.Models[id] = m.entry(id, p.NPM)
			}
			return nil
		})
		if count > maxModels {
			return errTooMany
		}
		if len(saved.Models) > 0 {
			providers[id] = saved
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(providers) == 0 {
		return nil, errors.New("it has no models in it")
	}
	return providers, nil
}

var errTooMany = fmt.Errorf("it has more than %d models in it", maxModels)

// members gives the members of an object one by one, so that a list that is far too
// long is given up before it takes up memory many times its size.
func members(data []byte, do func(name string, value json.RawMessage) error) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return errors.New("it is no JSON object")
	}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return err
		}
		name, _ := t.(string)
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return err
		}
		if err := do(name, value); err != nil {
			return err
		}
	}
	_, err := dec.Token() // else it was cut off
	return err
}

// isNoObject says whether the value as a whole had another type, and not a field of it.
func isNoObject(err error) bool {
	e, ok := errors.AsType[*json.UnmarshalTypeError](err)
	return ok && e.Field == ""
}

func (m *listed) entry(id, npm string) entry {
	e := entry{
		Efforts: m.efforts(), API: m.api(npm),
		Window: tokens(m.Limit.Context, leastWindow), Output: tokens(m.Limit.Output, leastOutput),
	}
	var prices *connect.Prices
	if json.Unmarshal(m.Cost, &prices) == nil && prices.Check() == nil {
		e.Prices = prices
	}
	if day, _ := m.Released.(string); dayForm.MatchString(day) {
		e.Since = day
	}
	// With a window for the chat and the reply together the chat alone may take less.
	if input := tokens(m.Limit.Input, leastWindow); input > 0 && (e.Window == 0 || input < e.Window) {
		e.Window = input
	}
	_, model := split(id)
	if maker, its, ok := strings.Cut(m.Canonical, "/"); ok && maker != "" && len(maker) <= maxID {
		e.Maker, e.Renamed = maker, alike(its) != alike(model)
	}
	return e
}

func tokens(v any, least float64) int64 {
	if n, ok := v.(float64); ok && n >= least && n <= mostTokens {
		return int64(n)
	}
	return 0
}

// efforts gives nil if a model reasons and the list names no level of it: a switch
// or a number of tokens is none. "default" is no level either, but what a server does
// that is told none.
func (m *listed) efforts() []string {
	var efforts []string
	for _, o := range m.Options {
		if o.Type != "effort" {
			continue
		}
		for _, v := range o.Values {
			word, _ := v.(string)
			if effortForm.MatchString(word) && word != "default" && !slices.Contains(efforts, word) && len(efforts) < maxEfforts {
				efforts = append(efforts, word)
			}
		}
	}
	if reasons, ok := m.Reasoning.(bool); ok && !reasons && len(m.Options) == 0 {
		return []string{}
	}
	return efforts
}

// packages are the clients that speak something else than Chat Completions. The list
// names for each provider a package for programs in JavaScript, and that is all
// that it says of an API. The names are those of the packages.
var packages = map[string]connect.API{
	"@ai-sdk/anthropic": connect.Messages,
	"@ai-sdk/openai":    connect.Responses,
	"@ai-sdk/azure":     connect.Responses,
}

// api gives the API over which a model is served by the one who has it. With any other
// package that is one of its own or Chat Completions, and that is what gateways
// translate to with the least loss.
func (m *listed) api(npm string) connect.API {
	switch m.Provider.Shape {
	case "responses":
		return connect.Responses
	case "completions":
		return connect.Chat
	}
	if m.Provider.NPM != "" {
		npm = m.Provider.NPM
	}
	if npm == "" {
		return ""
	}
	if api, ok := packages[npm]; ok {
		return api
	}
	return connect.Chat
}
