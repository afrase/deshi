package fake

import (
	"encoding/json"
	"slices"
)

// checkOptions checks what a request says besides its messages.
func checkOptions(b *messagesBody, models []Model) error {
	efforts := []string{"low", "medium", "high", "xhigh", "max"}
	if i := slices.IndexFunc(models, func(m Model) bool { return m.ID == b.Model }); i >= 0 {
		m := models[i]
		if m.Output > 0 && b.MaxTokens > m.Output {
			return invalid("max_tokens: %d > %d, which is the maximum allowed number of output tokens for %s", b.MaxTokens, m.Output, m.ID)
		}
		if err := m.takes(b); err != nil && !m.Silent {
			return err
		}
	}
	if e := b.OutputConfig.Effort; e != "" && !slices.Contains(efforts, e) {
		return invalid("output_config.effort: the model doesn't take %q", e)
	}
	if t := b.Thinking; t != (messagesThinking{}) && t.Type != "adaptive" {
		return invalid("thinking.type: %q is not supported", t.Type)
	}
	if err := checkCache(b.CacheControl); err != nil {
		return err
	}
	// The newest models can't be forced to call a tool.
	return checkTyped("tool_choice", b.ToolChoice, "auto", "none")
}

// takes says no to a field that the model doesn't take, to one at a time.
func (m Model) takes(b *messagesBody) error {
	if !m.Adaptive && b.Thinking.Type == "adaptive" {
		return invalid("adaptive thinking is not supported on this model")
	}
	if e := b.OutputConfig.Effort; e != "" && !slices.Contains(m.Efforts, e) {
		return invalid("output_config.effort: the model doesn't take %q", e)
	}
	return nil
}

// checkCache checks the mark for the cache, if it is there.
func checkCache(raw json.RawMessage) error {
	if len(raw) == 0 {
		return nil
	}
	var v struct {
		Type string `json:"type"`
		TTL  string `json:"ttl"`
	}
	if err := strict(raw, &v); err != nil || v.Type != "ephemeral" || !slices.Contains([]string{"", "5m", "1h"}, v.TTL) {
		return invalid("cache_control: it must be of the type ephemeral, with a ttl of 5m, 1h or none")
	}
	return nil
}

// checkTyped checks an object that has only a type, if it is there.
func checkTyped(field string, raw json.RawMessage, types ...string) error {
	if len(raw) == 0 {
		return nil
	}
	var v struct {
		Type string `json:"type"`
	}
	if err := strict(raw, &v); err != nil || !slices.Contains(types, v.Type) {
		return invalid("%s: it must be one of %q", field, types)
	}
	return nil
}

// checkTools gives the name of the first tool, "" if there is none.
func checkTools(raw json.RawMessage) (string, error) {
	if len(raw) == 0 {
		return "", nil
	}
	var tools []struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Schema      struct {
			Type string `json:"type"`
			// The rest of the schema is the tool's own affair.
			Properties json.RawMessage `json:"properties"`
			Required   []string        `json:"required"`
			Additional *bool           `json:"additionalProperties"`
		} `json:"input_schema"`
	}
	if err := strict(raw, &tools); err != nil {
		return "", invalid("tools: %v", err)
	}
	names := map[string]bool{}
	for i, t := range tools {
		if !callID.MatchString(t.Name) || t.Schema.Type != "object" {
			return "", invalid("tools.%d: it needs a name and an input_schema of the type object", i)
		}
		if names[t.Name] {
			return "", invalid("tools: tool names must be unique")
		}
		names[t.Name] = true
	}
	if len(tools) == 0 {
		return "", nil
	}
	return tools[0].Name, nil
}
