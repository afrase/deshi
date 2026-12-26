package deshi

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/orderedjson"
)

// maxNames is how many bytes the names of a server's tools may take.
const maxNames = 1500

// whole says all there is to say of a server but the shape of nested arguments:
// a line on itself, and one for each tool.
func (o *offer) whole() string {
	if !o.listed {
		return o.unknown()
	}
	var b strings.Builder
	b.WriteString(o.head(len(o.about)))
	if len(o.tools) == 0 {
		b.WriteString(" It has no tools.")
	}
	for _, t := range o.tools {
		b.WriteString("\n- " + signature(t))
		if t.Description != "" {
			b.WriteString(": " + oneLine(t.Description))
		}
	}
	return b.String()
}

// short has only names of tools, and at most so many bytes of them and of what
// the server says of itself.
func (o *offer) short(about, names int) string {
	if !o.listed {
		return o.unknown()
	}
	return o.head(about) + " " + o.names(names)
}

func (o *offer) unknown() string {
	return oneLine(o.name) + ": not connected yet: call mcp with this server to see its tools"
}

// head is the name of a server with at most so many bytes of what it says of
// itself.
func (o *offer) head(most int) string {
	head := oneLine(o.name) + ":"
	if about := start(oneLine(o.about), most); about != "" {
		head += " " + strings.TrimSuffix(about, ".") + "."
	}
	return head
}

// names gives those of the tools that fit, and how many more there are.
func (o *offer) names(most int) string {
	names := make([]string, len(o.tools))
	for i, t := range o.tools {
		names[i] = oneLine(t.Name)
	}
	all := strings.Join(names, ", ")
	if len(names) == 0 {
		return "It has no tools."
	}
	if len(all) <= most {
		return all
	}
	fit, size := 0, len("and 100 more")
	for _, name := range names {
		if size += len(name) + len(", "); size > most {
			break
		}
		fit++
	}
	if fit == 0 {
		return fmt.Sprintf("%d tools", len(names))
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:fit], ", "), len(names)-fit)
}

// explained is what the model gets that asks for one tool. Its last line stays
// when the rest is taken out to save room.
func (t Tool) explained(server string) finding {
	text := oneLine(server+": "+t.Name) + "\n"
	if about := strings.TrimSpace(t.Description); about != "" {
		text += about + "\n"
	}
	if takesNothing(t.Schema) {
		return finding{log.HowEnded, text + "It takes no arguments.", "Call it with `arguments` {}.", t.Asks}
	}
	return finding{log.HowEnded, text + "Its arguments as a JSON Schema: " + string(t.Schema), "To call it, give its `arguments` too.", t.Asks}
}

// signature is a tool with its arguments, as bake(loaves: integer, flour?).
func signature(t Tool) string {
	needed := required(t.Schema)
	var arguments []string
	for _, p := range properties(t.Schema) {
		argument := p.Name
		if !slices.Contains(needed, p.Name) {
			argument += "?"
		}
		if kind := typeOf(p.Value); kind != "string" {
			argument += ": " + kind
		}
		arguments = append(arguments, argument)
	}
	return oneLine(t.Name + "(" + strings.Join(arguments, ", ") + ")")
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

// missing gives the arguments that a call lacks.
func missing(schema, arguments json.RawMessage) []string {
	given, _ := orderedjson.ParseObject(arguments)
	return slices.DeleteFunc(required(schema), func(name string) bool { return given.Get(name) != nil })
}

func takesNothing(schema json.RawMessage) bool {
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

// oneLine keeps what a server says from looking like more than one line.
func oneLine(text string) string {
	return strings.Join(strings.Fields(strings.ToValidUTF8(text, "\uFFFD")), " ")
}

// start gives at most so many bytes of a text.
func start(text string, most int) string {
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
