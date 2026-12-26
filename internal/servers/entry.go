package servers

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/afrase/deshi/internal/orderedjson"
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

// faults is what is wrong with the fields of an entry.
type faults struct {
	all  []error
	lost []string // fields of which Server has nothing, so that a Save would lose them
}

func (f *faults) add(err error) {
	if err != nil {
		f.all = append(f.all, err)
	}
}

func (f *faults) Error() string {
	texts := make([]string, len(f.all))
	for i, err := range f.all {
		texts[i] = err.Error()
	}
	return strings.Join(texts, "; ")
}

// read gives the server of an entry. What can't be used has all the reasons in
// Err, and beside that as much of the entry as fits into a Server: whoever mends
// it has to see what else there is.
func (f format) read(name, source string, raw json.RawMessage) Server {
	s, bad := f.parse(raw)
	s.Name, s.Source, s.entry = name, source, raw
	if len(bad.all) > 0 {
		s.Err = bad
	} else {
		s.Err = s.check()
	}
	return s
}

func (f format) parse(raw json.RawMessage) (s Server, bad *faults) {
	bad = &faults{}
	o, err := orderedjson.ParseObject(raw)
	if err != nil {
		bad.add(errors.New("its entry is not a JSON object"))
		return s, bad
	}
	kind, err := text(o, fieldType)
	bad.add(err)
	s.Command, err = text(o, fieldCommand)
	bad.add(err)
	s.URL, err = text(o, fieldURL)
	bad.add(err)
	s.Kind, err = kindOf(kind, s)
	bad.add(err)
	// What is of the other kind means nothing, and isn't looked at. If nobody knows
	// the kind both may matter.
	if s.Kind == Remote {
		s.Command = ""
	} else {
		s.Args = list(o, fieldArgs, bad)
		s.Env = texts(o, fieldEnv, bad)
	}
	if s.Kind == Local {
		s.URL = ""
	} else {
		s.Headers = texts(o, fieldHeaders, bad)
		s.OAuth = readOAuth(o.Get(fieldOAuth), bad)
	}
	enabled, err := value(o, fieldEnabled, true, "true or false")
	bad.add(err)
	s.Off = !enabled
	s.Timeout, err = f.timeout(o)
	bad.add(err)
	return s, bad
}

// keeps says no to a server that would take the place of something in the entry
// which nobody could show.
func (f format) keeps(old json.RawMessage, s Server) error {
	if old == nil {
		return nil
	}
	is, bad := f.parse(old)
	for _, field := range bad.lost {
		given := map[string]bool{
			fieldArgs: len(s.Args) > 0, fieldEnv: len(s.Env) > 0, fieldHeaders: len(s.Headers) > 0, fieldOAuth: s.OAuth != OAuth{},
		}[field]
		if !given && (is.Kind == s.Kind || is.Kind == "") {
			return fmt.Errorf("the %s in its entry can't be read and would be lost: mend it in the file, or give another", field)
		}
	}
	return nil
}

func readOAuth(raw json.RawMessage, bad *faults) OAuth {
	var a OAuth
	if raw == nil || string(raw) == "null" {
		return a
	}
	o, err := orderedjson.ParseObject(raw)
	if err != nil {
		bad.add(fmt.Errorf("its %s has to be an object", fieldOAuth))
		bad.lost = append(bad.lost, fieldOAuth)
		return a
	}
	within := func(err error) {
		if err != nil {
			bad.add(fmt.Errorf("in its %s: %w", fieldOAuth, err))
		}
	}
	for _, f := range a.texts() {
		if *f.value, err = text(o, f.name); err != nil {
			*f.value = asText(o.Get(f.name))
		}
		within(err)
	}
	a.CallbackPort, err = value(o, fieldPort, 0, "a whole number")
	within(err)
	return a
}

// writeOAuth puts it into the object that is there. nil is for an empty one.
func writeOAuth(old json.RawMessage, a OAuth) orderedjson.Object {
	o, _ := orderedjson.ParseObject(old) // there may be none
	put := func(name string, v any, there bool) {
		if !there {
			o = slices.DeleteFunc(o, func(f orderedjson.Field) bool { return f.Name == name })
			return
		}
		raw, _ := orderedjson.Encode(v) // a text or a number can always be written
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

func (f format) timeout(o orderedjson.Object) (time.Duration, error) {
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
func value[T any](o orderedjson.Object, name string, or T, what string) (T, error) {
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

func text(o orderedjson.Object, name string) (string, error) { return value(o, name, "", "a text") }

// asText shows a value that has to be a text and is none, as the number of a port
// in env.
func asText(raw json.RawMessage) string {
	if raw == nil || string(raw) == "null" {
		return ""
	}
	return string(raw)
}

func list(o orderedjson.Object, name string, bad *faults) []string {
	raws, err := value[[]json.RawMessage](o, name, nil, "a list of texts")
	if err != nil {
		bad.add(err)
		if one, err := text(o, name); err == nil {
			return []string{one}
		}
		bad.lost = append(bad.lost, name)
		return nil
	}
	if len(raws) == 0 {
		return nil
	}
	all := make([]string, len(raws))
	for i, raw := range raws {
		if string(raw) == "null" || json.Unmarshal(raw, &all[i]) != nil {
			bad.add(fmt.Errorf("item %d of its %s has to be a text", i+1, name))
			all[i] = asText(raw)
		}
	}
	return all
}

func texts(o orderedjson.Object, name string, bad *faults) map[string]string {
	raw := o.Get(name)
	if raw == nil || string(raw) == "null" {
		return nil
	}
	fields, err := orderedjson.ParseObject(raw)
	if err != nil {
		bad.add(fmt.Errorf("its %s has to be an object with texts", name))
		bad.lost = append(bad.lost, name)
		return nil
	}
	var all map[string]string
	for _, f := range fields {
		var one string
		if string(f.Value) == "null" || json.Unmarshal(f.Value, &one) != nil {
			bad.add(fmt.Errorf("the value of %s in its %s has to be a text", start(f.Name), name))
			one = asText(f.Value)
		}
		if all == nil {
			all = map[string]string{}
		}
		all[f.Name] = one
	}
	return all
}

// write puts a server into the entry that is there, or a new one. What it
// doesn't know stays, and so does the order. What is of the other kind goes only
// if the kind has changed: else a Server doesn't show that it is there.
func (f format) write(old json.RawMessage, s Server) (json.RawMessage, error) {
	o, err := orderedjson.ParseObject(old)
	if err != nil { // there is none, or nothing that could be kept
		o = orderedjson.Object{}
	}
	put := func(name string, v any, there bool) {
		if err != nil {
			return
		}
		if !there {
			o = slices.DeleteFunc(o, func(f orderedjson.Field) bool { return f.Name == name })
			return
		}
		var raw json.RawMessage
		raw, err = orderedjson.Encode(v)
		o = o.With(name, raw)
	}
	err = nil

	before, _ := f.parse(old)
	changed := before.Kind != s.Kind
	// Without a type others take an entry for a program. One that says the same
	// in another way stays.
	kind, bad := text(o, fieldType)
	if is, unknown := kindOf(kind, Server{}); bad != nil || unknown != nil || is != s.Kind {
		put(fieldType, s.Kind, s.Kind != Local)
	}
	if s.Kind == Local || changed {
		put(fieldCommand, s.Command, s.Kind == Local)
		put(fieldArgs, s.Args, len(s.Args) > 0)
		put(fieldEnv, sameOrder(o.Get(fieldEnv), s.Env), len(s.Env) > 0)
	}
	if s.Kind == Remote || changed {
		put(fieldURL, s.URL, s.Kind == Remote)
		put(fieldHeaders, sameOrder(o.Get(fieldHeaders), s.Headers), len(s.Headers) > 0)
		oauth := writeOAuth(o.Get(fieldOAuth), s.OAuth)
		put(fieldOAuth, oauth, s.Kind == Remote && len(oauth) > 0)
	}
	if on, bad := value(o, fieldEnabled, true, ""); bad != nil || on == s.Off {
		put(fieldEnabled, false, s.Off)
	}
	put(fieldTimeout, float64(s.Timeout)/float64(f.unit), s.Timeout > 0)
	if err != nil {
		return nil, err
	}
	return orderedjson.Encode(o)
}

// sameOrder gives values in the order that they had in old, and new ones after
// them.
func sameOrder(old json.RawMessage, values map[string]string) orderedjson.Object {
	o, _ := orderedjson.ParseObject(old) // there may be none
	o = slices.DeleteFunc(o, func(f orderedjson.Field) bool {
		_, ok := values[f.Name]
		return !ok
	})
	for _, name := range slices.Sorted(maps.Keys(values)) {
		raw, _ := orderedjson.Encode(values[name]) // a text can always be written
		o = o.With(name, raw)
	}
	return o
}
