package notes

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/afrase/deshi/internal/orderedjson"
)

// properties gives a schema's in the order they stand there. One that can't be
// read has none.
func properties(schema json.RawMessage) orderedjson.Object {
	s, _ := orderedjson.ParseObject(schema)
	all, _ := orderedjson.ParseObject(s.Get("properties"))
	return all
}

func required(schema json.RawMessage) []string {
	var s struct{ Required []string }
	_ = json.Unmarshal(schema, &s) // the same
	return s.Required
}

// Missing gives the arguments that a call lacks.
func Missing(schema, arguments json.RawMessage) []string {
	given, _ := orderedjson.ParseObject(arguments)
	return slices.DeleteFunc(required(schema), func(name string) bool { return given.Get(name) != nil })
}

// TakesNothing reports whether the tool declares no arguments.
func TakesNothing(schema json.RawMessage) bool {
	var s struct{ AdditionalProperties any }
	_ = json.Unmarshal(schema, &s) // the same
	more, isBool := s.AdditionalProperties.(bool)
	return len(properties(schema)) == 0 && !more && (isBool || s.AdditionalProperties == nil)
}

// OneLine keeps what a server says from looking like more than one line.
func OneLine(text string) string {
	return strings.Join(strings.Fields(strings.ToValidUTF8(text, "\uFFFD")), " ")
}

// Start gives at most so many bytes of a text.
func Start(text string, most int) string {
	const more = "..."
	switch {
	case len(text) <= most:
		return text
	case most <= len(more):
		return ""
	default:
		return strings.ToValidUTF8(text[:most-len(more)], "") + more
	}
}

// Arguments gives those of a call, nil if they are no JSON object. Some models
// write the object as a text. given is false for null and for an empty text too.
func Arguments(received json.RawMessage) (arguments json.RawMessage, given bool) {
	var text string
	if json.Unmarshal(received, &text) == nil { // null too
		received = json.RawMessage(text)
	}
	if len(received) == 0 {
		return nil, false
	}
	if _, err := orderedjson.ParseObject(received); err != nil {
		return nil, true
	}
	return received, true
}
