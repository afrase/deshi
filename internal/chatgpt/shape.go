package chatgpt

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"

	"github.com/afrase/deshi/internal/orderedjson"
)

// unsupported are the fields that a plan takes no request with, and cache_control,
// which is only for gateways.
var unsupported = []string{
	"background", "conversation", "max_output_tokens", "max_tool_calls", "metadata", "moderation", "multi_agent", "previous_response_id",
	"prompt", "prompt_cache_retention", "safety_identifier", "temperature", "top_logprobs", "top_p", "truncation", "user", "cache_control",
}

// shape puts a request into the form that a plan takes. The tools go to the front of
// the input, since a plan takes no functions in the field for them. The same request
// always gives the same bytes, so what OpenAI has read before stays of use.
func shape(body []byte) ([]byte, error) {
	o, err := orderedjson.ParseObject(body)
	if err != nil {
		return nil, err
	}
	tools, input := bytes.TrimSpace(o.Get("tools")), bytes.TrimSpace(o.Get("input"))
	var items []json.RawMessage
	if json.Unmarshal(input, &items) != nil || len(items) == 0 {
		return nil, errors.New("it has no input")
	}
	o = slices.DeleteFunc(o, func(f orderedjson.Field) bool { return f.Name == "tools" || slices.Contains(unsupported, f.Name) })
	if len(tools) > 0 && !bytes.Equal(tools, []byte("[]")) && !bytes.Equal(tools, []byte("null")) {
		first := slices.Concat([]byte(`[{"type":"additional_tools","role":"developer","tools":`), tools, []byte("},"))
		o = o.With("input", append(first, input[1:]...))
	}
	return orderedjson.Encode(o.With("store", json.RawMessage("false")).With("stream", json.RawMessage("true")))
}

// list asks for the models of the plan, and gives them as other servers list theirs.
func (p *plan) list(req *http.Request) (*http.Response, error) {
	resp, err := p.send(req, nil)
	if err != nil || resp.StatusCode != http.StatusOK {
		return resp, err
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxList))
	_ = resp.Body.Close()
	if err != nil {
		return nil, err
	}
	return with(resp, listed(body)), nil
}

// listed gives a list that it can't read as it is, and whoever asked says so. An entry
// or a field that it can't read is one in the new list too, so that it is known to have
// gaps.
func listed(body []byte) []byte {
	var plans struct{ Models []json.RawMessage }
	if json.Unmarshal(body, &plans) != nil || plans.Models == nil {
		return body
	}
	type efforts struct {
		All []string `json:"supported_efforts"`
	}
	type model struct {
		ID        string   `json:"id"`
		Name      string   `json:"display_name,omitempty"`
		Endpoints []string `json:"supported_endpoints"`
		Window    int64    `json:"context_length,omitempty"`
		Reasoning any      `json:"reasoning,omitempty"`
	}
	all := []model{}
	for _, raw := range plans.Models {
		var m struct {
			Slug       string
			Name       string `json:"display_name"`
			Visibility string
		}
		// OpenAI's documentation has only the fields above. These are used if they are there.
		var more struct {
			Window int64                     `json:"context_window"`
			Levels []struct{ Effort string } `json:"supported_reasoning_levels"`
		}
		if json.Unmarshal(raw, &m) != nil || m.Slug == "" {
			all = append(all, model{})
			continue
		}
		if m.Visibility != "list" {
			continue
		}
		one := model{ID: m.Slug, Name: m.Name, Endpoints: []string{"/v1/responses"}}
		if json.Unmarshal(raw, &more) == nil {
			one.Window = more.Window
			var levels []string
			for _, level := range more.Levels {
				levels = append(levels, level.Effort)
			}
			if levels != nil {
				one.Reasoning = efforts{levels}
			}
		} else {
			one.Reasoning = "unreadable" // where an object has to be
		}
		all = append(all, one)
	}
	anew, err := encode(map[string]any{"data": all})
	if err != nil {
		return body
	}
	return anew
}
