package api

import (
	"encoding/json"

	"github.com/afrase/deshi/internal/connect"
	"github.com/afrase/deshi/internal/orderedjson"
)

// supported has whatever the server wrote. In a *bool a "yes" would be a no.
type supported struct{ Supported any }

// said is nil if the server doesn't say true or false.
func (s supported) said() *bool {
	if yes, ok := s.Supported.(bool); ok {
		return &yes
	}
	return nil
}

// odd says that there is something else than true or false.
func (s supported) odd() bool { return s.Supported != nil && s.said() == nil }

// capabilities is what Anthropic's list says of a model beside its size.
type capabilities struct {
	Effort   json.RawMessage
	Thinking struct {
		supported

		Types struct{ Adaptive supported }
	}
}

// adaptive says whether the model takes adaptive thinking, nil if the server
// doesn't.
func (c *capabilities) adaptive() *bool {
	if said := c.Thinking.Types.Adaptive.said(); said != nil {
		return said
	}
	if said := c.Thinking.said(); said != nil && !*said {
		return said
	}
	return nil
}

// odd says that something of it can't be read.
func (c *capabilities) odd() bool {
	return c.Thinking.odd() || c.Thinking.Types.Adaptive.odd() || c.oddEffort()
}

func (c *capabilities) oddEffort() bool {
	if len(c.Effort) == 0 || string(c.Effort) == "null" {
		return false
	}
	var all supported
	var levels map[string]json.RawMessage
	odd := json.Unmarshal(c.Effort, &all) != nil || json.Unmarshal(c.Effort, &levels) != nil || all.odd()
	for name, raw := range levels {
		var level supported
		odd = odd || name != "supported" && json.Unmarshal(raw, &level) != nil || level.odd()
	}
	return odd
}

// efforts gives nil if the server says nothing of them, and an empty list if
// it says that there are none. Levels that can't be read don't say that.
func (c *capabilities) efforts() []string {
	fields, err := orderedjson.ParseObject(c.Effort)
	if err != nil {
		return nil
	}
	var all supported
	_ = json.Unmarshal(c.Effort, &all)
	yes := all.said()
	none := yes != nil && !*yes
	said := none
	levels := []string{}
	for _, f := range fields {
		var level supported
		// The field "supported" itself is no object.
		if json.Unmarshal(f.Value, &level) != nil || level.said() == nil {
			continue
		}
		said = true
		if *level.said() {
			levels = append(levels, f.Name)
		}
	}
	if !said || len(levels) == 0 && !none && c.oddEffort() {
		return nil
	}
	connect.SortEfforts(levels) // the fields of an object have no order
	return levels
}
