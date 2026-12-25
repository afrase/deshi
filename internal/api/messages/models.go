package messages

import (
	"cmp"
	"context"
	"encoding/json"
	"net/url"
	"slices"

	"github.com/afrase/deshi/internal/api"
)

// supported is nil inside if the server doesn't say.
type supported struct{ Supported *bool }

type modelInfo struct {
	ID     string
	Name   string `json:"display_name"`
	Window int64  `json:"max_input_tokens"`
	Output int64  `json:"max_tokens"`
	// Capabilities may have any form on a compatible server.
	Capabilities json.RawMessage
}

type capabilities struct {
	Effort   json.RawMessage
	Thinking struct {
		supported

		Types struct{ Adaptive supported }
	}
}

// Models asks for the whole list, page by page.
func (a *Adapter) Models(ctx context.Context) ([]api.Model, error) {
	var models []api.Model
	query := url.Values{"limit": {"1000"}}
	for range 100 { // a server whose list never ends is broken
		var page struct {
			Data    []modelInfo
			HasMore bool   `json:"has_more"`
			LastID  string `json:"last_id"`
		}
		if err := a.conn.Get(ctx, "/v1/models", query, a.header(), "data", &page); err != nil {
			return nil, err
		}
		for _, m := range page.Data {
			var can capabilities
			_ = json.Unmarshal(m.Capabilities, &can) // what doesn't fit is not said
			models = append(models, api.Model{
				ID: m.ID, Name: cmp.Or(m.Name, m.ID), Window: m.Window, Output: m.Output,
				Adaptive: can.adaptive(), Efforts: can.efforts(),
			})
		}
		if !page.HasMore || page.LastID == "" {
			break
		}
		query.Set("after_id", page.LastID)
	}
	return models, nil
}

// adaptive says whether the model takes adaptive thinking, nil if the server
// doesn't.
func (c *capabilities) adaptive() *bool {
	if said := c.Thinking.Types.Adaptive.Supported; said != nil {
		return said
	}
	if said := c.Thinking.Supported; said != nil && !*said {
		return said
	}
	return nil
}

// Efforts are the values the API defines, the weakest first. Which of them a
// model takes is the server's to say.
var Efforts = []string{"low", "medium", "high", "xhigh", "max"}

// efforts gives nil if the server says nothing of them, and an empty list if
// it says that there are none. The server tells no order. A level that this
// code doesn't know goes to the end.
func (c *capabilities) efforts() []string {
	fields, err := api.ParseObject(c.Effort)
	if err != nil {
		return nil
	}
	var all supported
	_ = json.Unmarshal(c.Effort, &all)
	said := all.Supported != nil && !*all.Supported
	levels := []string{}
	for _, f := range fields {
		var level supported
		// The field "supported" itself is no object.
		if json.Unmarshal(f.Value, &level) != nil || level.Supported == nil {
			continue
		}
		said = true
		if *level.Supported {
			levels = append(levels, f.Name)
		}
	}
	if !said {
		return nil
	}
	rank := func(level string) int {
		if i := slices.Index(Efforts, level); i >= 0 {
			return i
		}
		return len(Efforts)
	}
	slices.SortStableFunc(levels, func(a, b string) int { return cmp.Compare(rank(a), rank(b)) })
	return levels
}
