package messages

import (
	"cmp"
	"context"
	"encoding/json"
	"net/url"
	"slices"

	"github.com/afrase/deshi/internal/api"
)

type supported struct{ Supported bool }

type modelInfo struct {
	ID           string
	Name         string `json:"display_name"`
	Window       int64  `json:"max_input_tokens"`
	Output       int64  `json:"max_tokens"`
	Capabilities struct {
		Effort   json.RawMessage
		Thinking struct{ Types struct{ Adaptive supported } }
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
			models = append(models, api.Model{
				ID: m.ID, Name: cmp.Or(m.Name, m.ID), Window: m.Window, Output: m.Output,
				Adaptive: m.Capabilities.Thinking.Types.Adaptive.Supported,
				Efforts:  efforts(m.Capabilities.Effort),
			})
		}
		if !page.HasMore || page.LastID == "" {
			break
		}
		query.Set("after_id", page.LastID)
	}
	return models, nil
}

// known efforts in the order of their strength, which the server doesn't
// tell. A new one goes to the end.
var known = []string{"low", "medium", "high", "xhigh", "max"}

// efforts gives nil if the server says nothing of them.
func efforts(raw json.RawMessage) []string {
	fields, err := api.ParseObject(raw)
	if err != nil {
		return nil
	}
	levels := []string{}
	for _, f := range fields {
		var s supported
		// The field "supported" itself is no object.
		if json.Unmarshal(f.Value, &s) == nil && s.Supported {
			levels = append(levels, f.Name)
		}
	}
	rank := func(level string) int {
		if i := slices.Index(known, level); i >= 0 {
			return i
		}
		return len(known)
	}
	slices.SortStableFunc(levels, func(a, b string) int { return cmp.Compare(rank(a), rank(b)) })
	return levels
}
