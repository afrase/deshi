package mcp

import (
	"encoding/base64"
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// A binding maps an HTTP header to a path in the arguments. Only a chain
// of properties from the root can identify a single value without having
// to interpret JSON Schema.
type bindings map[string][]string

func headersOf(schema any) (bindings, bool) {
	result := bindings{}
	ok := result.walk(schema, []string{})
	if len(result) == 0 {
		result = nil
	}
	return result, ok
}

// A nil path means that a schema isn't reachable through properties
// alone. Check subschemas, not examples, defaults or other data.
func (b bindings) walk(schema any, path []string) bool {
	fields, _ := schema.(object)
	if raw, ok := fields["x-mcp-header"]; ok && !b.bind(path, raw, fields["type"]) {
		return false
	}
	for key, value := range fields {
		switch key {
		case "properties", "$defs", "definitions", "dependencies", "dependentSchemas", "patternProperties":
			props, _ := value.(object)
			for name, child := range props {
				next := path
				if key != "properties" {
					next = nil
				} else if next != nil {
					next = append(next, name)
				}
				if !b.walk(child, next) {
					return false
				}
			}
		case "if", "then", "else", "not", "allOf", "anyOf", "oneOf", "contains", "items", "prefixItems", "additionalItems",
			"additionalProperties", "propertyNames", "unevaluatedItems", "unevaluatedProperties", "contentSchema":
			subs, list := value.([]any)
			if !list {
				subs = []any{value}
			}
			for _, sub := range subs {
				if !b.walk(sub, nil) {
					return false
				}
			}
		}
	}
	return true
}

func (b bindings) bind(path []string, raw, kind any) bool {
	name, _ := raw.(string)
	if len(path) == 0 || !headerName(name) {
		return false
	}
	switch kind {
	case "string", "integer", "boolean":
	default:
		return false
	}
	header := http.CanonicalHeaderKey("Mcp-Param-" + name)
	if _, repeated := b[header]; repeated {
		return false
	}
	b[header] = slices.Clone(path)
	return true
}

func headerName(s string) bool {
	for _, r := range s {
		if r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || strings.ContainsRune("!#$%&'*+-.^_`|~", r) {
			continue
		}
		return false
	}
	return s != ""
}

func (c *Client) bindingsFor(tool string) bindings {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, t := range c.tools {
		if t.Name == tool {
			return t.headers
		}
	}
	return nil
}

func (b bindings) headersFor(tool string, arguments json.RawMessage) http.Header {
	headers := http.Header{}
	headers.Set("Mcp-Name", headerValue(tool))
	var args object
	if len(b) == 0 || unpack(arguments, &args) != nil {
		return headers
	}
	for header, path := range b {
		var value any = args
		for _, name := range path {
			fields, _ := value.(object)
			value = fields[name]
		}
		switch v := value.(type) {
		case string:
			headers.Set(header, headerValue(v))
		case bool:
			headers.Set(header, strconv.FormatBool(v))
		case json.Number:
			if f, err := v.Float64(); err == nil && math.Abs(f) < 1<<53 && f == math.Trunc(f) {
				headers.Set(header, strconv.FormatInt(int64(f), 10))
			}
		}
	}
	return headers
}

// The protocol wraps unsafe strings, and strings that could be mistaken
// for a wrapped value, in the same base64 envelope.
func headerValue(s string) string {
	const start = "=?base64?"
	if strings.TrimSpace(s) != s || strings.HasPrefix(s, start) && strings.HasSuffix(s, "?=") || strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r > 0x7e }) {
		return start + base64.StdEncoding.EncodeToString([]byte(s)) + "?="
	}
	return s
}
