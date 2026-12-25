package api

import (
	"cmp"
	"encoding/json"
	"slices"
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

// rank sorts the levels that a server names. It gives them in an object, whose
// fields have no order. No level is ever offered because it stands here.
var rank = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}

// efforts gives nil if the server says nothing of them, and an empty list if
// it says that there are none. A level without a rank goes to the end.
func (c *capabilities) efforts() []string {
	fields, err := ParseObject(c.Effort)
	if err != nil {
		return nil
	}
	var all supported
	_ = json.Unmarshal(c.Effort, &all)
	yes := all.said()
	said := yes != nil && !*yes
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
	if !said {
		return nil
	}
	place := func(level string) int {
		if i := slices.Index(rank, level); i >= 0 {
			return i
		}
		return len(rank)
	}
	slices.SortStableFunc(levels, func(a, b string) int { return cmp.Compare(place(a), place(b)) })
	return levels
}
