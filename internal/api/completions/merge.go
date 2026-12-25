package completions

import (
	"bytes"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
)

// A server may send fields that no documentation of this API has, above all what
// the model thought. They come in pieces like the text, and have to go back whole.

// unknown gives the fields of a piece but for those that are known here.
func unknown(fields map[string]json.RawMessage, known ...string) map[string]any {
	all := map[string]any{}
	for name, raw := range fields {
		if v := value(raw); v != nil && !slices.Contains(known, name) {
			all[name] = v
		}
	}
	return all
}

// value reads a field of a piece. nil is for one with nothing in it.
func value(raw json.RawMessage) any {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	_ = dec.Decode(&v) // it is a part of what was read before
	switch some := v.(type) {
	case string:
		if some == "" {
			return nil
		}
	case []any:
		if len(some) == 0 {
			return nil
		}
	default:
	}
	return v
}

// labels are the fields that name a thing and come again whole with each piece of
// it. All other strings go on where the last piece ended.
var labels = map[string]bool{"type": true, "id": true, "format": true, "role": true, "name": true, "index": true}

// merge puts a piece to what came before it: strings are joined, objects are
// merged field by field and lists item by item. was is nil at first. A string that
// is still growing is a *strings.Builder: see plain.
func merge(was, more any) any {
	switch more := more.(type) {
	case nil:
		return was
	case string:
		b, ok := was.(*strings.Builder)
		if !ok {
			b = &strings.Builder{}
		}
		b.WriteString(more)
		return b
	case map[string]any:
		all, ok := was.(map[string]any)
		if !ok {
			all = map[string]any{}
		}
		for name, v := range more {
			if labels[name] && v != nil {
				all[name] = v
			} else if v = merge(all[name], v); v != nil {
				all[name] = v
			}
		}
		return all
	case []any:
		all, _ := was.([]any)
		for _, item := range more {
			if i := place(all, item); i >= 0 {
				all[i] = merge(all[i], item)
			} else {
				all = append(all, merge(nil, item))
			}
		}
		return all
	default:
		return more
	}
}

// place finds the item of a list that a piece goes on with, or gives -1. Most
// servers number them. Without a number only a thought goes on, until its
// signature ends it.
func place(all []any, piece any) int {
	p, ok := piece.(map[string]any)
	if !ok || len(all) == 0 {
		return -1
	}
	if index, ok := p["index"]; ok {
		return slices.IndexFunc(all, func(item any) bool {
			o, _ := item.(map[string]any)
			return reflect.DeepEqual(o["index"], index) // it may be anything, and == panics on a list
		})
	}
	last, _ := all[len(all)-1].(map[string]any)
	if p["type"] == "thinking" && last["type"] == "thinking" && last["signature"] == nil {
		return len(all) - 1
	}
	return -1
}

// plain gives a merged value as it is written.
func plain(v any) any {
	switch v := v.(type) {
	case *strings.Builder:
		return v.String()
	case map[string]any:
		out := make(map[string]any, len(v))
		for name, field := range v {
			out[name] = plain(field)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = plain(item)
		}
		return out
	default:
		return v
	}
}

func sorted(fields map[string]any) []string { return slices.Sorted(maps.Keys(fields)) }
