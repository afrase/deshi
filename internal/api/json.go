package api

import (
	"encoding/json"
	"slices"

	"github.com/afrase/deshi/internal/orderedjson"
)

// Merge puts patch over a JSON object: its fields replace those of the same
// name, objects are merged field by field, and null removes a field. That
// is a JSON merge patch, RFC 7386.
func Merge(object, patch json.RawMessage) (json.RawMessage, error) {
	from, err := orderedjson.ParseObject(patch)
	if err != nil {
		return nil, err
	}
	var to orderedjson.Object
	if orderedjson.IsObject(object) {
		if to, err = orderedjson.ParseObject(object); err != nil {
			return nil, err
		}
	}
	for _, f := range from {
		if string(f.Value) == "null" {
			to = slices.DeleteFunc(to, func(old orderedjson.Field) bool { return old.Name == f.Name })
			continue
		}
		if orderedjson.IsObject(f.Value) {
			if f.Value, err = Merge(to.Get(f.Name), f.Value); err != nil {
				return nil, err
			}
		}
		to = to.With(f.Name, f.Value)
	}
	return orderedjson.Encode(to)
}
