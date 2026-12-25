package servers

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/afrase/deshi/internal/api"
)

// The fields of an entry. A file may have others, of a newer version or of
// another program, and they stay as they are.
const (
	fieldType    = "type"
	fieldCommand = "command"
	fieldArgs    = "args"
	fieldEnv     = "env"
	fieldURL     = "url"
	fieldHeaders = "headers"
	fieldEnabled = "enabled"
	fieldTimeout = "timeout"
	fieldOAuth   = "oauth"
)

// Those in the object oauth.
const (
	fieldClient   = "clientId"
	fieldSecret   = "clientSecret"
	fieldPort     = "callbackPort"
	fieldMetadata = "authServerMetadataUrl"
	fieldScopes   = "scopes"
)

// format is what differs between the harness's own file and a project's.
type format struct {
	unit  time.Duration // of a timeout
	least float64       // a shorter timeout counts as none
}

var (
	ownFormat = format{unit: time.Second}
	// Other programs read a project's file too, and there it is milliseconds.
	projectFormat = format{unit: time.Millisecond, least: 1000}
)

// read gives the server of an entry. What can't be used has the reason in Err.
func (f format) read(name, source string, raw json.RawMessage) Server {
	s := Server{Name: name, Source: source}
	fail := func(err error) Server {
		s.Err = err
		return s
	}
	o, err := api.ParseObject(raw)
	if err != nil {
		return fail(errors.New("its entry is not a JSON object"))
	}
	kind, err := text(o, fieldType)
	if err != nil {
		return fail(err)
	}
	if s.Command, err = text(o, fieldCommand); err != nil {
		return fail(err)
	}
	if s.URL, err = text(o, fieldURL); err != nil {
		return fail(err)
	}
	if s.Kind, err = kindOf(kind, s); err != nil {
		return fail(err)
	}
	// What is of the other kind means nothing, and isn't looked at.
	if s.Kind == Local {
		s.URL = ""
		s.Args, err = list(o, fieldArgs)
		if err == nil {
			s.Env, err = texts(o, fieldEnv)
		}
	} else {
		s.Command = ""
		s.Headers, err = texts(o, fieldHeaders)
		if err == nil {
			s.OAuth, err = readOAuth(o.Get(fieldOAuth))
		}
	}
	if err != nil {
		return fail(err)
	}
	enabled, err := value(o, fieldEnabled, true, "true or false")
	if err != nil {
		return fail(err)
	}
	s.Off = !enabled
	if s.Timeout, err = f.timeout(o); err != nil {
		return fail(err)
	}
	s.Err = s.check()
	return s
}

func readOAuth(raw json.RawMessage) (OAuth, error) {
	var a OAuth
	if raw == nil || string(raw) == "null" {
		return a, nil
	}
	o, err := api.ParseObject(raw)
	if err != nil {
		return a, fmt.Errorf("its %s has to be an object", fieldOAuth)
	}
	for _, f := range a.texts() {
		if *f.value, err = text(o, f.name); err != nil {
			return OAuth{}, fmt.Errorf("in its %s: %w", fieldOAuth, err)
		}
	}
	if a.CallbackPort, err = value(o, fieldPort, 0, "a whole number"); err != nil {
		return OAuth{}, fmt.Errorf("in its %s: %w", fieldOAuth, err)
	}
	return a, nil
}

// writeOAuth puts it into the object that is there. nil is for an empty one.
func writeOAuth(old json.RawMessage, a OAuth) api.Object {
	o, _ := api.ParseObject(old) // there may be none
	put := func(name string, v any, there bool) {
		if !there {
			o = slices.DeleteFunc(o, func(f api.Field) bool { return f.Name == name })
			return
		}
		raw, _ := api.Encode(v) // a text or a number can always be written
		o = o.With(name, raw)
	}
	for _, f := range a.texts() {
		put(f.name, *f.value, *f.value != "")
	}
	put(fieldPort, a.CallbackPort, a.CallbackPort != 0)
	return o
}

func kindOf(kind string, s Server) (Kind, error) {
	switch kind {
	case "":
		if s.Command == "" && s.URL != "" {
			return Remote, nil
		}
		return Local, nil
	case string(Local):
		return Local, nil
	case string(Remote), "streamable-http": // the same by the name that the standard has for it
		return Remote, nil
	case "sse":
		return "", errors.New(`it is of the type "sse", which MCP has given up and which isn't supported: most such servers have another address by now, for the type "http"`)
	default:
		return "", fmt.Errorf("the type %q is not known: it is %q or %q", start(kind), Local, Remote)
	}
}

func (f format) timeout(o api.Object) (time.Duration, error) {
	n, err := value(o, fieldTimeout, 0.0, "a number")
	switch {
	case err != nil:
		return 0, err
	case f == ownFormat && (n < 0 || n > maxTimeout.Seconds()):
		return 0, errTimeout
	case n < f.least:
		return 0, nil
	}
	return time.Duration(min(n*float64(f.unit), float64(maxTimeout))), nil
}

// value reads a field, and gives or if there is none. The error of the JSON
// package would quote what stands there, and that can be a key.
func value[T any](o api.Object, name string, or T, what string) (T, error) {
	raw := o.Get(name)
	if raw == nil || string(raw) == "null" {
		return or, nil
	}
	v := or
	if json.Unmarshal(raw, &v) != nil {
		return or, fmt.Errorf("its %s has to be %s", start(name), what)
	}
	return v, nil
}

func text(o api.Object, name string) (string, error) { return value(o, name, "", "a text") }

func list(o api.Object, name string) ([]string, error) {
	raws, err := value[[]json.RawMessage](o, name, nil, "a list of texts")
	if err != nil || len(raws) == 0 {
		return nil, err
	}
	all := make([]string, len(raws))
	for i, raw := range raws {
		if string(raw) == "null" || json.Unmarshal(raw, &all[i]) != nil {
			return nil, fmt.Errorf("item %d of its %s has to be a text", i+1, name)
		}
	}
	return all, nil
}

func texts(o api.Object, name string) (map[string]string, error) {
	var all map[string]string
	raw := o.Get(name)
	if raw == nil || string(raw) == "null" {
		return all, nil
	}
	fields, err := api.ParseObject(raw)
	if err != nil {
		return nil, fmt.Errorf("its %s has to be an object with texts", name)
	}
	for _, f := range fields {
		var one string
		if string(f.Value) == "null" || json.Unmarshal(f.Value, &one) != nil {
			return nil, fmt.Errorf("the value of %s in its %s has to be a text", start(f.Name), name)
		}
		if all == nil {
			all = map[string]string{}
		}
		all[f.Name] = one
	}
	return all, nil
}

// write puts a server into the entry that is there, or a new one. What it
// doesn't know stays, and so does the order.
func (f format) write(old json.RawMessage, s Server) (json.RawMessage, error) {
	o, err := api.ParseObject(old)
	if err != nil { // there is none, or nothing that could be kept
		o = api.Object{}
	}
	put := func(name string, v any, there bool) {
		if err != nil {
			return
		}
		if !there {
			o = slices.DeleteFunc(o, func(f api.Field) bool { return f.Name == name })
			return
		}
		var raw json.RawMessage
		raw, err = api.Encode(v)
		o = o.With(name, raw)
	}
	err = nil

	// Without a type others take an entry for a program. One that says the same
	// in another way stays.
	kind, bad := text(o, fieldType)
	if is, unknown := kindOf(kind, Server{}); bad != nil || unknown != nil || is != s.Kind {
		put(fieldType, s.Kind, s.Kind != Local)
	}
	put(fieldCommand, s.Command, s.Kind == Local)
	put(fieldArgs, s.Args, len(s.Args) > 0)
	put(fieldEnv, sameOrder(o.Get(fieldEnv), s.Env), len(s.Env) > 0)
	put(fieldURL, s.URL, s.Kind == Remote)
	put(fieldHeaders, sameOrder(o.Get(fieldHeaders), s.Headers), len(s.Headers) > 0)
	oauth := writeOAuth(o.Get(fieldOAuth), s.OAuth)
	put(fieldOAuth, oauth, s.Kind == Remote && len(oauth) > 0)
	if on, bad := value(o, fieldEnabled, true, ""); bad != nil || on == s.Off {
		put(fieldEnabled, false, s.Off)
	}
	put(fieldTimeout, float64(s.Timeout)/float64(f.unit), s.Timeout > 0)
	if err != nil {
		return nil, err
	}
	return api.Encode(o)
}

// sameOrder gives values in the order that they had in old, and new ones after
// them.
func sameOrder(old json.RawMessage, values map[string]string) api.Object {
	o, _ := api.ParseObject(old) // there may be none
	o = slices.DeleteFunc(o, func(f api.Field) bool {
		_, ok := values[f.Name]
		return !ok
	})
	for _, name := range slices.Sorted(maps.Keys(values)) {
		raw, _ := api.Encode(values[name]) // a text can always be written
		o = o.With(name, raw)
	}
	return o
}
