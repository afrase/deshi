package notes

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/afrase/deshi/internal/orderedjson"
)

// Signature is a tool with its arguments, as bake(loaves: integer, flour?).
func Signature(name string, schema json.RawMessage) string {
	needed := required(schema)
	var arguments []string
	for _, p := range properties(schema) {
		argument := p.Name
		if !slices.Contains(needed, p.Name) {
			argument += "?"
		}
		if kind := typeOf(p.Value); kind != "string" {
			argument += ": " + kind
		}
		arguments = append(arguments, argument)
	}
	return OneLine(name + "(" + strings.Join(arguments, ", ") + ")")
}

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

// typeOf gives the type of an argument in one word. null beside another type is
// left out: the argument may be missing then.
func typeOf(schema json.RawMessage) string {
	var s struct {
		Type         any
		Items        json.RawMessage
		AnyOf, OneOf []json.RawMessage
	}
	_ = json.Unmarshal(schema, &s) // the same
	var kinds []string
	switch t := s.Type.(type) {
	case string:
		kinds = []string{t}
	case []any:
		for _, one := range t {
			kinds = append(kinds, fmt.Sprint(one))
		}
	default:
		for _, one := range slices.Concat(s.AnyOf, s.OneOf) {
			kinds = append(kinds, typeOf(one))
		}
	}
	if len(kinds) > 1 {
		kinds = slices.DeleteFunc(kinds, func(kind string) bool { return kind == "null" })
	}
	switch {
	case len(kinds) != 1:
		return "any"
	case kinds[0] == "array":
		return typeOf(s.Items) + "[]"
	default:
		return kinds[0]
	}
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
