package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
)

// Object is a JSON object whose fields keep their order and their bytes.
// What a server sent has to go back as it came, also what isn't known here.
type Object []Field

// Field is one field of an Object.
type Field struct {
	Name  string
	Value json.RawMessage
}

// ParseObject reads a JSON object.
func ParseObject(data []byte) (Object, error) {
	if !json.Valid(data) || !isObject(data) {
		return nil, errors.New("it is not a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if _, err := dec.Token(); err != nil { // the opening brace
		return nil, err
	}
	o := Object{}
	at := map[string]int{} // With would look through all of them for each
	for dec.More() {
		name, err := dec.Token()
		if err != nil {
			return nil, err
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, err
		}
		s, ok := name.(string)
		if !ok {
			continue
		}
		if i, twice := at[s]; twice {
			o[i].Value = value
			continue
		}
		at[s] = len(o)
		o = append(o, Field{s, value})
	}
	return o, nil
}

// isObject tells an object from other valid JSON.
func isObject(data []byte) bool {
	return bytes.HasPrefix(bytes.TrimLeft(data, " \t\r\n"), []byte("{"))
}

// Get gives a field's value, or nil.
func (o Object) Get(name string) json.RawMessage {
	for _, f := range o {
		if f.Name == name {
			return f.Value
		}
	}
	return nil
}

// With changes a field where it stands, or adds it at the end. The result
// takes the place of o, as with append.
func (o Object) With(name string, value json.RawMessage) Object {
	for i, f := range o {
		if f.Name == name {
			o[i].Value = value
			return o
		}
	}
	return append(o, Field{name, value})
}

// MarshalJSON writes the fields in their order.
func (o Object) MarshalJSON() ([]byte, error) {
	out := []byte{'{'}
	for i, f := range o {
		if i > 0 {
			out = append(out, ',')
		}
		name, err := Encode(f.Name)
		if err != nil {
			return nil, err
		}
		out = append(append(append(out, name...), ':'), f.Value...)
	}
	return append(out, '}'), nil
}

// Merge puts patch over a JSON object: its fields replace those of the same
// name, objects are merged field by field, and null removes a field. That
// is a JSON merge patch, RFC 7386.
func Merge(object, patch json.RawMessage) (json.RawMessage, error) {
	from, err := ParseObject(patch)
	if err != nil {
		return nil, err
	}
	var to Object
	if isObject(object) {
		if to, err = ParseObject(object); err != nil {
			return nil, err
		}
	}
	for _, f := range from {
		if string(f.Value) == "null" {
			to = slices.DeleteFunc(to, func(old Field) bool { return old.Name == f.Name })
			continue
		}
		if isObject(f.Value) {
			if f.Value, err = Merge(to.Get(f.Name), f.Value); err != nil {
				return nil, err
			}
		}
		to = to.With(f.Name, f.Value)
	}
	return Encode(to)
}

// Encode is json.Marshal without the escapes for HTML, which would change
// raw JSON. The log writes JSON the same way, so what has gone through here
// has the same bytes when it is read back.
func Encode(v any) (json.RawMessage, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}
