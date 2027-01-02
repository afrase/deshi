package connect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const madeUp = "sk-" + "rye-0123456789"

var errNone = errors.New("no such key")

// memory keeps keys as the system's store does.
type memory struct {
	keys map[string]string
	fail error

	fresh int // how often a key was read again
}

func (m *memory) Get(_ context.Context, name string) ([]byte, error) {
	key, ok := m.keys[name]
	if !ok {
		return nil, errNone
	}
	return []byte(key), m.fail
}

func (m *memory) Known(name string) []byte {
	if key, ok := m.keys[name]; ok {
		return []byte(key)
	}
	return nil
}

func (m *memory) Fresh(ctx context.Context, name string) ([]byte, error) {
	m.fresh++
	return m.Get(ctx, name)
}

func (m *memory) Set(_ context.Context, name string, key []byte) error {
	if m.fail == nil {
		m.keys[name] = string(key)
	}
	return m.fail
}

func (m *memory) Delete(_ context.Context, name string) error {
	if m.fail == nil {
		delete(m.keys, name)
	}
	return m.fail
}

func newStore(t *testing.T) (*Store, *memory) {
	t.Helper()
	keys := &memory{keys: map[string]string{}}
	return New(filepath.Join(t.TempDir(), "home"), keys), keys
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func get(t *testing.T, s *Store, name string) Connection {
	t.Helper()
	c, err := s.Get(name)
	must(t, err)
	return c
}

func write(t *testing.T, s *Store, text string) {
	t.Helper()
	must(t, os.MkdirAll(s.home, 0o700))
	must(t, os.WriteFile(filepath.Join(s.home, connectionsName), []byte(text), 0o600))
}

func read(t *testing.T, s *Store) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(s.home, connectionsName))
	must(t, err)
	return string(data)
}

func TestSaveAndList(t *testing.T) {
	s, _ := newStore(t)
	if all, err := s.List(); err != nil || all != nil {
		t.Fatalf("nothing saved gave %v, %v", all, err)
	}
	bakery := Connection{
		Name: "bakery", API: Chat, BaseURL: "http://oven.example:8080/v1/", KeyEnv: "OVEN_KEY",
		Headers: map[string]string{"X-Team": "${TEAM}", "X-Empty": ""}, Extra: map[API]json.RawMessage{Chat: json.RawMessage(`{"cache_control":null,"a":"<b>&"}`)},
		Reasoning: "reasoning_content", Silence: 90 * time.Second,
		Limits: map[string]Limits{"rye/large": {Window: 200000, Output: 32000}, "oat": {}},
		Models: map[string]Said{"rye/large": {API: Responses, Efforts: []string{"low", "very-high"}}, "oat": {NoEffort: true}},
	}
	garden := Connection{Name: "garden", API: Messages, BaseURL: "https://garden.example"}
	must(t, s.Save(bakery))
	must(t, s.Save(garden))
	all, err := New(s.home, nil).List()
	must(t, err)
	for i := range all {
		all[i].rev = "" // it is random
		for api, extra := range all[i].Extra {
			all[i].Extra[api], err = marshal(extra)
			must(t, err)
		}
	}
	if want := []Connection{bakery, garden}; !reflect.DeepEqual(all, want) {
		t.Errorf("got  %+v\nwant %+v", all, want)
	}

	garden.API = Responses
	must(t, s.Save(garden))
	must(t, s.Delete("bakery"))
	if all, err = s.List(); err != nil || len(all) != 1 || all[0].API != Responses {
		t.Errorf("after a change and a delete: %+v, %v", all, err)
	}
	if err := s.Delete("bakery"); err == nil {
		t.Error("what isn't there was deleted")
	}
	entries, err := os.ReadDir(s.home)
	must(t, err)
	for _, e := range entries {
		info, err := e.Info()
		must(t, err)
		if info.Mode() != 0o600 || !slices.Contains([]string{connectionsName, lockName}, e.Name()) {
			t.Errorf("%s has the mode %v", e.Name(), info.Mode())
		}
	}
}

func TestRefused(t *testing.T) {
	s, _ := newStore(t)
	good := Connection{Name: "bakery", API: Messages, BaseURL: "https://oven.example"}
	for name, change := range map[string]func(*Connection){
		"no name":             func(c *Connection) { c.Name = "" },
		"a slash":             func(c *Connection) { c.Name = "a/b" },
		"a space":             func(c *Connection) { c.Name = "a b" },
		"a line break":        func(c *Connection) { c.Name = "a\n" },
		"a dash first":        func(c *Connection) { c.Name = "-a" },
		"a long name":         func(c *Connection) { c.Name = strings.Repeat("a", 65) },
		"an unknown API":      func(c *Connection) { c.API = "telepathy" },
		"no address":          func(c *Connection) { c.BaseURL = "" },
		"no scheme":           func(c *Connection) { c.BaseURL = "oven.example" },
		"another scheme":      func(c *Connection) { c.BaseURL = "ftp://oven.example" },
		"no host":             func(c *Connection) { c.BaseURL = "https://:443" },
		"a password":          func(c *Connection) { c.BaseURL = "https://me:" + madeUp + "@oven.example" },
		"a broken password":   func(c *Connection) { c.BaseURL = "https://me:" + madeUp + "%zz@oven.example" },
		"a query":             func(c *Connection) { c.BaseURL = "https://oven.example?key=" + madeUp },
		"a key as variable":   func(c *Connection) { c.KeyEnv = madeUp },
		"extra that is null":  func(c *Connection) { c.Extra = map[API]json.RawMessage{Chat: json.RawMessage(`null`)} },
		"extra that is wrong": func(c *Connection) { c.Extra = map[API]json.RawMessage{Chat: json.RawMessage(`{"a":`)} },
		"extra for no API":    func(c *Connection) { c.Extra = map[API]json.RawMessage{"": json.RawMessage(`{}`)} },
		"a silence below 0":   func(c *Connection) { c.Silence = -1 },
		"a window below 0":    func(c *Connection) { c.Limits = map[string]Limits{"rye": {Window: -1}} },
		"a model's API":       func(c *Connection) { c.Models = map[string]Said{"rye": {API: "telepathy"}} },
		"an empty effort":     func(c *Connection) { c.Models = map[string]Said{"rye": {Efforts: []string{"low", ""}}} },
		"an effort and none":  func(c *Connection) { c.Models = map[string]Said{"rye": {Efforts: []string{"low"}, NoEffort: true}} },
	} {
		c := good
		change(&c)
		err := s.Save(c)
		if err == nil {
			t.Errorf("%s was taken", name)
		} else if strings.Contains(err.Error(), madeUp) {
			t.Errorf("%s: the key is in the error: %v", name, err)
		}
	}
	must(t, s.Save(good))
}

func TestReasoningCannotReplaceTheReply(t *testing.T) {
	for _, field := range []string{"role", "content", "name", "refusal", "tool_calls", "tool_call_id", "function_call", "audio", "annotations"} {
		t.Run(field, func(t *testing.T) {
			s, _ := newStore(t)
			c := Connection{Name: "bakery", BaseURL: "https://oven.example", Reasoning: "thoughts"}
			must(t, s.Save(c))
			before := read(t, s)
			c.Reasoning = field
			if err := s.Save(c); err == nil || !strings.Contains(err.Error(), "reasoning") {
				t.Errorf("saving gave %v", err)
			}
			if read(t, s) != before || get(t, s, c.Name).Reasoning != "thoughts" {
				t.Fatal("the failed save changed the connection")
			}
			write(t, s, strings.Replace(before, `"thoughts"`, `"`+field+`"`, 1))
			if _, err := s.Get(c.Name); err == nil || !strings.Contains(err.Error(), "reasoning") {
				t.Errorf("reading gave %v", err)
			}
		})
	}
}

// What the model is sent of a chat is not a setting's to change, nor to remove. So it
// is said of an entry that somebody wrote by hand too.
func TestExtraFieldsThatCarryTheChat(t *testing.T) {
	s, _ := newStore(t)
	for api, names := range map[API]string{
		Messages: "messages system tools model stream", Responses: "input instructions tools model stream", Chat: "messages tools model stream",
	} {
		for name := range strings.FieldsSeq(names) {
			for _, value := range []string{`[]`, `null`} {
				extra := json.RawMessage(`{"metadata": {}, "` + name + `": ` + value + `}`)
				err := s.Save(Connection{Name: "bakery", BaseURL: "https://oven.example", Extra: map[API]json.RawMessage{api: extra}})
				want := `the extra fields for ` + string(api) + ` can't have "` + name + `"`
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("%s of %s: got %v", extra, api, err)
				}
				write(t, s, `{"connections": [{"name": "bakery", "url": "https://oven.example", "extras": {"`+string(api)+`": `+string(extra)+`}}]}`)
				if _, err := s.Get("bakery"); err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("%s of %s in the file: got %v", extra, api, err)
				}
				write(t, s, `{}`)
			}
		}
	}
	// A field of one API is nothing to another.
	must(t, s.Save(Connection{Name: "bakery", BaseURL: "https://oven.example", Extra: map[API]json.RawMessage{Chat: json.RawMessage(`{"system": "", "input": 1}`)}}))
}

// People write this part of the file by hand, and one mistake in it makes the
// connection unusable. So each is named.
func TestWhatIsWrongWithAModel(t *testing.T) {
	s, _ := newStore(t)
	for entry, want := range map[string]string{
		`"models": {"rye": {"efforts": ["low"], "no_effort": true}}`:                   `the model "rye": no_effort says`,
		`"models": {"rye": {"efforts": ["low", "very high"]}}`:                         `the model "rye": effort 2 of its list has a space`,
		`"models": {"rye": {"efforts": [""]}}`:                                         `the model "rye": effort 1 of its list is empty`,
		`"models": {"rye": {"efforts": ["` + strings.Repeat("a", maxEffort+1) + `"]}}`: `the model "rye": effort 1 of its list is longer than 64 bytes`,
		`"models": {"": {"efforts": ["low"]}}`:                                         "a model without an id",
		`"models": {"rye": {"api": "telex"}}`:                                          `the model "rye": the API "telex" is not known`,
		`"limits": {"": {"window": 9}}`:                                                "a model without an id",
		`"limits": {"rye": {"window": -9}}`:                                            `the model "rye": a limit can't be below zero`,
	} {
		write(t, s, `{"connections": [{"name": "bakery", "url": "https://oven.example", `+entry+`}]}`)
		if _, err := s.Get("bakery"); err == nil || !strings.Contains(err.Error(), "can't be used: ") || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", entry, err)
		}
	}
}

// A key goes to the host it was given for and to no other.
func TestKeyStaysWithItsHost(t *testing.T) {
	s, keys := newStore(t)
	base := Connection{Name: "bakery", API: Messages, BaseURL: "https://oven.example"}
	for _, c := range []struct {
		change Connection
		keeps  bool
	}{
		{Connection{API: Messages, BaseURL: "https://OVEN.example:443/v2/"}, true},
		{Connection{API: Responses, BaseURL: "https://oven.example", KeyEnv: "OVEN_KEY"}, true},
		{Connection{API: Messages, BaseURL: "https://garden.example"}, false},
		{Connection{API: Messages, BaseURL: "https://oven.example.garden.example"}, false},
		{Connection{API: Messages, BaseURL: "https://oven.example:8443"}, false},
		{Connection{API: Messages, BaseURL: "http://oven.example"}, false},
		{Connection{API: Messages, BaseURL: "http://oven.example:443"}, false},
	} {
		must(t, s.Save(base))
		must(t, s.SetKey("bakery", []byte("  "+madeUp+"\n")))
		if got, err := s.Key(t.Context(), get(t, s, "bakery")); err != nil || string(got) != madeUp {
			t.Fatalf("the key is %q, %v", got, err)
		}
		c.change.Name = "bakery"
		must(t, s.Save(c.change))
		now := get(t, s, "bakery")
		got, err := s.Key(t.Context(), now)
		must(t, err)
		if now.HasKey != c.keeps || (got != nil) != c.keeps || len(keys.keys) == 1 != c.keeps {
			t.Errorf("%s: HasKey %v, key %q, %d stored", now.Address(), now.HasKey, got, len(keys.keys))
		}
		if !c.keeps {
			// A connection that a turn took before the change finds none either.
			now.HasKey = true
			if _, err := s.Key(t.Context(), now); !errors.Is(err, errNone) {
				t.Errorf("%s: %v", now.Address(), err)
			}
		}
		must(t, s.Delete("bakery"))
		if len(keys.keys) > 0 {
			t.Errorf("after the delete there is %v", keys.keys)
		}
	}
}

// Older versions took a Messages connection without an address for the vendor's
// own. It gets the address, and its key is still there.
func TestAConnectionWithoutAnAddress(t *testing.T) {
	s, keys := newStore(t)
	const vendor = "https://api.anthropic.com"
	keys.keys[keyName("own", vendor+":443")] = madeUp
	write(t, s, `{"connections": [{"name": "own", "api": "messages", "key_for": "`+vendor+`:443"}, {"name": "pond", "api": "chat"}]}`)
	if all, err := s.List(); len(all) != 1 || all[0].BaseURL != vendor || err == nil || !strings.Contains(err.Error(), `"pond"`) {
		t.Errorf("got %+v, %v", all, err)
	}
	c := get(t, s, "own")
	must(t, s.Save(c))
	if text := read(t, s); !strings.Contains(text, `"url": "`+vendor+`"`) {
		t.Errorf("after a save the file has %s", text)
	}
	if key, err := s.Key(t.Context(), get(t, s, "own")); err != nil || string(key) != madeUp {
		t.Errorf("the key is %q, %v", key, err)
	}
}

// Somebody edits the address in the file. The key isn't used there, and a
// new one takes its place.
func TestAddressEditedByHand(t *testing.T) {
	s, keys := newStore(t)
	must(t, s.Save(Connection{Name: "bakery", API: Messages, BaseURL: "https://oven.example"}))
	must(t, s.SetKey("bakery", []byte(madeUp)))
	text := read(t, s)
	write(t, s, strings.Replace(text, `"url": "https://oven.example"`, `"url": "https://garden.example"`, 1))
	c := get(t, s, "bakery")
	if key, err := s.Key(t.Context(), c); c.BaseURL != "https://garden.example" || c.HasKey || key != nil || err != nil {
		t.Errorf("%+v, key %q, %v", c, key, err)
	}
	must(t, s.SetKey("bakery", []byte("new")))
	if len(keys.keys) != 1 || !get(t, s, "bakery").HasKey {
		t.Errorf("stored: %v", keys.keys)
	}
}

func TestKeyRefused(t *testing.T) {
	s, keys := newStore(t)
	must(t, s.Save(Connection{Name: "bakery", API: Messages, BaseURL: "https://oven.example"}))
	for _, key := range []string{"", " \n", madeUp + "\n" + madeUp, madeUp + " x", madeUp + "ü"} {
		if err := s.SetKey("bakery", []byte(key)); err == nil || strings.Contains(err.Error(), madeUp) {
			t.Errorf("%q: %v", key, err)
		}
	}
	if err := s.SetKey("garden", []byte(madeUp)); err == nil {
		t.Error("a key for no connection was taken")
	}

	// A store that is locked: nothing changes, so it can be tried again.
	must(t, s.SetKey("bakery", []byte(madeUp)))
	before := read(t, s)
	keys.fail = errors.New("locked")
	for name, err := range map[string]error{
		"set":    s.SetKey("bakery", []byte("new")),
		"move":   s.Save(Connection{Name: "bakery", API: Messages, BaseURL: "https://garden.example"}),
		"delete": s.Delete("bakery"),
	} {
		if !errors.Is(err, keys.fail) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if after := read(t, s); after != before {
		t.Errorf("the file has changed: %s", after)
	}
	if strings.Contains(before, madeUp) {
		t.Error("the key is in the file")
	}
}

// What a newer version wrote stays, at each level.
func TestUnknownFieldsStay(t *testing.T) {
	s, _ := newStore(t)
	write(t, s, `{
		"theme": {"dark": true},
		"connections": [
			{"name": "bakery", "api": "messages", "URL": "https://oven.example", "silence": "5m", "proxy": "p<1>",
			 "limits": {"rye": {"window": 5, "images": 9}, "oat": {"images": 1}}},
			{"name": "garden", "api": "telepathy", "url": 7}
		]
	}`)
	c := get(t, s, "bakery")
	c.BaseURL, c.Silence = "https://garden.example", 0
	c.Limits = map[string]Limits{"rye": {Output: 3}}
	must(t, s.Save(c))
	must(t, s.Save(Connection{Name: "new", API: Chat, BaseURL: "https://pond.example"}))
	var got, want any
	must(t, json.Unmarshal([]byte(read(t, s)), &got))
	must(t, json.Unmarshal([]byte(`{
		"theme": {"dark": true},
		"connections": [
			{"name": "bakery", "url": "https://garden.example", "proxy": "p<1>",
			 "limits": {"rye": {"output": 3, "images": 9}}},
			{"name": "garden", "api": "telepathy", "url": 7},
			{"name": "new", "speaks": "chat", "url": "https://pond.example"}
		]
	}`), &want))
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

// A connection that was broken by hand hides no other, and saving it anew
// repairs it.
func TestBrokenByHand(t *testing.T) {
	s, _ := newStore(t)
	write(t, s, `{"connections": [
		{"name": "bakery", "api": "messages", "silence": 300},
		{"name": "garden", "api": "chat", "url": "https://garden.example"},
		{"name": "garden", "api": "messages"},
		{"name": "pond", "api": "chat", "url": "https://pond.example", "silence": "long"},
		{"name": "shed", "api": "chat", "url": "https://shed.example", "limits": {"rye": 5}},
		"what"
	]}`)
	all, err := s.List()
	if len(all) != 1 || all[0].Name != "garden" || all[0].old || all[0].API != "" || err == nil {
		t.Errorf("got %+v, %v", all, err)
	}
	for _, name := range []string{"bakery", "garden", "pond", "shed"} {
		if !strings.Contains(err.Error(), `"`+name+`"`) {
			t.Errorf("%s is not in the error: %v", name, err)
		}
	}
	if _, err := s.Get("bakery"); err == nil {
		t.Error("a broken connection was given")
	}
	must(t, s.Save(Connection{Name: "bakery", API: Messages, BaseURL: "https://oven.example"}))
	if c := get(t, s, "bakery"); c.Silence != 0 {
		t.Errorf("got %+v", c)
	}

	// A file that is no JSON is never written over.
	write(t, s, `{"connections": [`)
	if err := s.Save(Connection{Name: "bakery", API: Messages, BaseURL: "https://oven.example"}); err == nil || !strings.Contains(err.Error(), connectionsName) {
		t.Errorf("a broken file: %v", err)
	}
	if got := read(t, s); got != `{"connections": [` {
		t.Errorf("the broken file is now %s", got)
	}
}

// Many programs save at once, and somebody reads all the while.
func TestTwoPrograms(t *testing.T) {
	s, _ := newStore(t)
	const programs, each = 8, 5
	errs := make(chan error, programs)
	for p := range programs {
		go func() {
			own := New(s.home, &memory{keys: map[string]string{}})
			var err error
			for i := range each {
				c := Connection{Name: fmt.Sprintf("c%d-%d", p, i), API: Messages, BaseURL: "https://oven.example"}
				_, listErr := own.List()
				err = errors.Join(err, own.Save(c), own.SaveListing(c, Listing{Models: []Model{{ID: "rye"}}}), listErr)
			}
			errs <- err
		}()
	}
	for range programs {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	all, err := s.List()
	must(t, err)
	if len(all) != programs*each {
		t.Errorf("%d connections, want %d", len(all), programs*each)
	}
	for _, c := range all {
		if l, err := s.Listing(c); err != nil || len(l.Models) != 1 {
			t.Errorf("%s: %v, %v", c.Name, l, err)
		}
	}
}

func TestListing(t *testing.T) {
	s, _ := newStore(t)
	c := Connection{Name: "bakery", BaseURL: "https://oven.example", Limits: map[string]Limits{
		"rye": {Output: 5}, "spelt": {Window: 7}, "oat": {},
	}, Models: map[string]Said{"rye": {API: Chat}, "millet": {Efforts: []string{"low"}}}}
	must(t, s.Save(c))
	typed := []Model{{ID: "millet"}, {ID: "oat"}, {ID: "rye", Limits: Limits{Output: 5}}, {ID: "spelt", Limits: Limits{Window: 7}}}
	want := func(c Connection, want Listing) {
		t.Helper()
		if got, err := s.Listing(c); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("got  %+v, %v\nwant %+v", got, err, want)
		}
	}
	want(c, Listing{Key: KeyBearer, Models: typed})

	wheat := Model{
		ID: "wheat", Name: "Wheat", Limits: Limits{Window: 1, Output: 2}, APIs: []API{Responses, Chat},
		Adaptive: new(true), Efforts: []string{"low", "high"},
	}
	rye := Model{ID: "rye", Limits: Limits{Window: 3, Output: 4}, Adaptive: new(false), Efforts: []string{}}
	must(t, s.SaveListing(c, Listing{Root: new("/v1"), Key: KeyBearer, Models: []Model{wheat, rye}}))
	rye.Limits.Output = 5
	listed := Listing{Root: new("/v1"), Key: KeyBearer, Models: []Model{wheat, rye, {ID: "millet"}, {ID: "oat"}, {ID: "spelt", Limits: Limits{Window: 7}}}}
	want(c, listed)

	// What a server names later stays until it is asked again.
	must(t, s.Learn(c, "oat", Chat, Found{Refused: []string{"max"}, Efforts: []string{"low", "high"}}))
	must(t, s.Learn(c, "oat", Chat, Found{Refused: []string{"max", "low"}, Without: []string{"include"}}))
	listed.Found = map[string]map[API]Found{"oat": {Chat: {
		Efforts: []string{"low", "high"}, Refused: []string{"max", "low"}, Without: []string{"include"},
	}}}
	want(c, listed)

	// Another address has other models.
	moved := c
	moved.BaseURL = "https://garden.example"
	want(moved, Listing{Key: KeyBearer, Models: typed})
	must(t, s.Learn(moved, "oat", Messages, Found{NoEffort: true}))
	want(c, listed) // it has not moved yet
	must(t, s.Save(moved))
	must(t, s.Learn(moved, "oat", Messages, Found{NoEffort: true}))
	want(moved, Listing{Key: KeyBearer, Models: typed, Found: map[string]map[API]Found{"oat": {Messages: {NoEffort: true}}}})
	want(c, Listing{Key: KeyBearer, Models: typed})

	must(t, s.Delete("bakery"))
	want(moved, Listing{Key: KeyBearer, Models: typed})
}

// A turn goes on at the address that it began with, also when the user has corrected
// that. What it learns there changes nothing of what is known of the new one, and it
// brings no deleted connection back.
func TestWhatIsLearnedAtAnOldAddress(t *testing.T) {
	s, _ := newStore(t)
	old := Connection{Name: "bakery", BaseURL: "https://oven.example"}
	must(t, s.Save(old))
	now := old
	now.BaseURL += "/v1"
	must(t, s.Save(now))
	must(t, s.SaveListing(now, Listing{Key: KeyBearer, Models: []Model{{ID: "rye", Limits: Limits{Window: 9}}}}))
	learn := func() {
		t.Helper()
		must(t, s.Moved(old, "rye", []API{Responses}, Chat))
		must(t, s.Learn(old, "rye", Chat, Found{NoEffort: true}))
		must(t, s.Reached(old, KeyHeader, ""))
		if err := s.SaveListing(old, Listing{Models: []Model{{ID: "oat"}}}); err == nil {
			t.Error("the list of another address was kept")
		}
	}
	learn()
	if l, err := s.Listing(now); err != nil || len(l.Models) != 1 || l.Models[0].Limits.Window != 9 || l.Found != nil || l.Key != KeyBearer {
		t.Errorf("then it knows %+v, %v", l, err)
	}
	must(t, s.Delete("bakery"))
	learn()
	must(t, s.Save(old))
	if l, err := s.Listing(old); err != nil || l.Models != nil || l.Found != nil {
		t.Errorf("a new one of the name begins with %+v, %v", l, err)
	}
}

// The server's longest reply has to leave room for the chat in a window that the
// user typed. One that the user typed too is left alone.
func TestTheReplyInATypedWindow(t *testing.T) {
	s, _ := newStore(t)
	c := Connection{Name: "bakery", BaseURL: "https://oven.example"}
	must(t, s.Save(c))
	for _, l := range []struct{ server, typed, want Limits }{
		{Limits{Window: 200_000, Output: 64_000}, Limits{}, Limits{Window: 200_000, Output: 64_000}},
		{Limits{Window: 200_000, Output: 64_000}, Limits{Window: 60_000}, Limits{Window: 60_000, Output: 15_000}},
		{Limits{Window: 200_000, Output: 8000}, Limits{Window: 60_000}, Limits{Window: 60_000, Output: 8000}},
		{Limits{Window: 200_000, Output: 64_000}, Limits{Window: 60_000, Output: 32_000}, Limits{Window: 60_000, Output: 32_000}},
		{Limits{Output: 64_000}, Limits{Window: 60_000}, Limits{Window: 60_000, Output: 15_000}},
		{Limits{Window: 200_000}, Limits{Window: 60_000}, Limits{Window: 60_000}},
	} {
		c.Limits = map[string]Limits{"rye": l.typed}
		must(t, s.SaveListing(c, Listing{Models: []Model{{ID: "rye", Limits: l.server}}}))
		if got, err := s.Listing(c); err != nil || len(got.Models) != 1 || got.Models[0].Limits != l.want {
			t.Errorf("%+v with %+v typed: got %+v, %v", l.server, l.typed, got, err)
		}
	}
}

// What an older version wrote is still read. What the server didn't say is
// another answer than no there, although that version left a no out. Its API was
// nobody's choice, and its extra fields are for that API alone.
func TestFilesOfAnOlderVersion(t *testing.T) {
	s, _ := newStore(t)
	write(t, s, `{"connections": [{"name": "bakery", "api": "messages", "url": "https://oven.example", "extra": {"a": 1}}]}`)
	must(t, os.WriteFile(filepath.Join(s.home, modelsName), []byte(`{"bakery":{"from":"messages https://oven.example","models":[
		{"id":"rye","efforts":["low"]},{"id":"oat","efforts":[]},{"id":"spelt","adaptive":true,"efforts":["low"]},{"id":"wheat"}]}}`), 0o600))
	c := get(t, s, "bakery")
	if c.API != "" || len(c.Extra) != 1 || string(c.Extra[Messages]) != `{"a": 1}` {
		t.Errorf("got %+v", c)
	}
	low := []string{"low"}
	only := []API{Messages} // which alone names efforts so
	want := Listing{Root: new("/v1"), Key: KeyHeader, Models: []Model{
		{ID: "rye", Adaptive: new(false), Efforts: low, APIs: only},
		{ID: "oat", Adaptive: new(false), Efforts: []string{}},
		{ID: "spelt", Adaptive: new(true), Efforts: low, APIs: only}, {ID: "wheat"},
	}}
	check := func(when string) {
		t.Helper()
		if got, err := s.Listing(c); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s\ngot  %+v, %v\nwant %+v", when, got, err, want)
		}
	}
	check("as it was")
	must(t, s.Learn(c, "wheat", Messages, Found{Refused: low}))
	want.Found = map[string]map[API]Found{"wheat": {Messages: {Refused: low}}}
	check("written anew")

	// Of a model that says nothing the old API says nothing either.
	l, err := s.Listing(c)
	must(t, err)
	for id, want := range map[string]API{"rye": Messages, "oat": Responses, "wheat": Responses} {
		if m := l.Model(c, id, ""); m.API != want {
			t.Errorf("%s is asked over %s", id, m.API)
		}
	}

	// How the server is reached stays, whatever the user picks.
	c.API = Chat
	must(t, s.Save(c))
	if now := get(t, s, "bakery"); now.API != Chat || !now.old || len(now.Extra[Messages]) == 0 {
		t.Errorf("after a save: %+v", now)
	}
	c.API, c.BaseURL = "", "https://oven.example/"
	must(t, s.Save(c))
	if now := get(t, s, "bakery"); !now.old {
		t.Errorf("at the same address: %+v", now)
	}
	// With the version in the address the paths may begin right behind it.
	c.BaseURL = "https://oven.example/v1"
	must(t, s.Save(c))
	c = get(t, s, "bakery")
	if l, err := s.Listing(c); err != nil || c.old || l.Root != nil {
		t.Errorf("at another address: %+v, %+v, %v", c, l, err)
	}
}

// What is known of a model comes from the server's list, its refusals and the
// user, and each is named.
func TestWhatIsKnownOfAModel(t *testing.T) {
	low, all, none := []string{"low"}, []string{"low", "high"}, []string{}
	for name, c := range map[string]struct {
		listed []string
		said   Said
		found  Found
		want   []string
		from   Source
	}{
		"nobody says":             {nil, Said{}, Found{}, nil, FromNobody},
		"the server does":         {all, Said{}, Found{}, all, FromServer},
		"it says none":            {none, Said{}, Found{}, none, FromServer},
		"a refusal names them":    {nil, Said{}, Found{Efforts: all, Refused: []string{"max"}}, all, FromRefusal},
		"a listed one is refused": {all, Said{}, Found{Refused: []string{"high"}, Efforts: []string{"low", "mid"}}, low, FromServer},
		"all are refused":         {all, Said{}, Found{Refused: all}, nil, FromNobody},
		"it knows no such field":  {all, Said{}, Found{NoEffort: true}, none, FromRefusal},
		"only the user does":      {nil, Said{Efforts: all}, Found{}, all, FromUser},
		"the user adds one":       {low, Said{Efforts: []string{"high", "low"}}, Found{}, all, FromServer},
		"the user mistyped it":    {nil, Said{Efforts: []string{"hihg"}}, Found{Refused: []string{"hihg"}}, nil, FromNobody},
		"beside a good one":       {nil, Said{Efforts: []string{"hihg"}}, Found{Refused: []string{"hihg"}, Efforts: all}, all, FromRefusal},
		"the user says none":      {all, Said{NoEffort: true}, Found{}, none, FromUser},
		"the user knows better":   {none, Said{Efforts: low}, Found{NoEffort: true}, low, FromUser},
	} {
		l := Listing{Models: []Model{{ID: "rye", Efforts: c.listed}}, Found: map[string]map[API]Found{"rye": {Messages: c.found, Responses: {NoEffort: true}}}}
		m := l.Model(Connection{Models: map[string]Said{"rye": c.said}}, "rye", Messages)
		if !reflect.DeepEqual(m.Efforts, c.want) || m.EffortsFrom != c.from || m.API != Messages {
			t.Errorf("%s: got %#v", name, m)
		}
	}
}

// The user comes first, then the server's list, then what a turn has shown, and
// then the order in which all are tried.
func TestTheAPIOfAModel(t *testing.T) {
	no := Found{No: true}
	for name, c := range map[string]struct {
		conn   Connection
		listed []API
		found  map[API]Found
		want   []API
		from   Source
	}{
		"nobody says":            {Connection{}, nil, nil, []API{Responses, Messages, Chat}, FromNobody},
		"the server does":        {Connection{}, []API{Messages}, nil, []API{Messages, Responses, Chat}, FromServer},
		"it lists them all":      {Connection{}, []API{Messages, Chat, Responses}, nil, []API{Responses, Messages, Chat}, FromServer},
		"a turn has shown it":    {Connection{}, nil, map[API]Found{Responses: no}, []API{Messages, Chat, Responses}, FromRefusal},
		"two have refused it":    {Connection{}, nil, map[API]Found{Responses: no, Messages: no}, []API{Chat, Responses, Messages}, FromRefusal},
		"the list was wrong":     {Connection{}, []API{Responses}, map[API]Found{Responses: no}, []API{Messages, Chat, Responses}, FromRefusal},
		"the user, for all":      {Connection{API: Messages}, []API{Responses}, nil, []API{Messages}, FromUser},
		"the user, for this one": {Connection{API: Messages, Models: map[string]Said{"rye": {API: Responses}}}, nil, map[API]Found{Responses: no}, []API{Responses}, FromUser},
		"the user, for another":  {Connection{Models: map[string]Said{"oat": {API: Messages}}}, nil, nil, []API{Responses, Messages, Chat}, FromNobody},
		"of an older version":    {Connection{old: true}, nil, nil, []API{Responses, Messages, Chat}, FromNobody},
		"only the last one":      {Connection{}, []API{Chat}, nil, []API{Chat, Responses, Messages}, FromServer},
	} {
		l := Listing{Models: []Model{{ID: "rye", APIs: c.listed}}, Found: map[string]map[API]Found{"rye": c.found}}
		if got, from := l.APIsFor(c.conn, "rye"); !slices.Equal(got, c.want) || from != c.from {
			t.Errorf("%s: got %q, %q", name, got, from)
		}
	}
}

// A public list comes after the user, the server and its refusals, and before what
// most models take.
func TestWhatAPublicListAdds(t *testing.T) {
	low, all, none, usual := []string{"low"}, []string{"low", "high"}, []string{}, []string{"low", "max"}
	refused := func(efforts ...string) Found { return Found{Refused: efforts} }
	for name, c := range map[string]struct {
		listed, public []string
		said           Said
		found          Found
		want           []string
		from           Source
	}{
		"it names them":            {nil, all, Said{}, Found{}, all, FromCatalog},
		"it says none":             {nil, none, Said{}, Found{}, none, FromCatalog},
		"the server knows better":  {low, all, Said{}, Found{}, low, FromServer},
		"the server says none":     {none, all, Said{}, Found{}, none, FromServer},
		"a refusal named them":     {nil, all, Said{}, Found{Efforts: low}, low, FromRefusal},
		"no such field":            {nil, all, Said{}, Found{NoEffort: true}, none, FromRefusal},
		"the user says none":       {nil, all, Said{NoEffort: true}, Found{}, none, FromUser},
		"the user adds one":        {nil, low, Said{Efforts: []string{"odd"}}, Found{}, []string{"low", "odd"}, FromCatalog},
		"the user, against a none": {nil, none, Said{Efforts: low}, Found{}, low, FromUser},
		"one is refused":           {nil, all, Said{}, refused("high"), low, FromCatalog},
		"nobody knows":             {nil, nil, Said{}, Found{}, usual, FromOthers},
		"nobody but the user":      {nil, nil, Said{Efforts: []string{"odd"}}, Found{}, []string{"odd"}, FromUser},
		"one of those is refused":  {nil, nil, Said{}, refused("max"), low, FromOthers},
		"all are":                  {nil, nil, Said{}, refused("max", "low"), nil, FromNobody},
		"its own are all refused":  {nil, all, Said{}, refused("high", "low"), []string{"max"}, FromOthers},
	} {
		l := Listing{
			Models: []Model{{ID: "rye", Efforts: c.listed}}, Found: map[string]map[API]Found{"rye": {Responses: c.found}},
			Public: func(string) Public { return Public{Efforts: c.public} }, Usual: usual,
		}
		m := l.Model(Connection{Models: map[string]Said{"rye": c.said}}, "rye", "")
		if !slices.Equal(m.Efforts, c.want) || (m.Efforts == nil) != (c.want == nil) || m.EffortsFrom != c.from {
			t.Errorf("%s: got %q from %q", name, m.Efforts, m.EffortsFrom)
		}
	}
	if !slices.Equal(usual, []string{"low", "max"}) || !slices.Equal(all, []string{"low", "high"}) {
		t.Error("the lists were changed")
	}
}

func TestTheSizeInAPublicList(t *testing.T) {
	public := Limits{Window: 200_000, Output: 64_000}
	for name, c := range map[string]struct {
		server, typed, public Limits
		named                 int64 // in a refusal, as the longest reply
		want                  Limits
		from                  Source
	}{
		"nobody else says":        {Limits{}, Limits{}, public, 0, Limits{Window: 200_000, Output: 50_000}, FromCatalog},
		"the server does":         {Limits{Window: 100_000, Output: 90_000}, Limits{}, public, 0, Limits{Window: 100_000, Output: 90_000}, FromServer},
		"the server's window":     {Limits{Window: 100_000}, Limits{}, public, 0, Limits{Window: 100_000, Output: 25_000}, FromServer},
		"the server's reply":      {Limits{Output: 8_000}, Limits{}, public, 0, Limits{Window: 200_000, Output: 8_000}, FromCatalog},
		"the server's long reply": {Limits{Output: 64_000}, Limits{}, public, 0, Limits{Window: 200_000, Output: 64_000}, FromCatalog},
		"the user's window":       {Limits{}, Limits{Window: 40_000}, public, 0, Limits{Window: 40_000, Output: 10_000}, FromUser},
		"the user's reply":        {Limits{}, Limits{Output: 90_000}, public, 0, Limits{Window: 200_000, Output: 90_000}, FromCatalog},
		"the server refused more": {Limits{}, Limits{}, public, 16_000, Limits{Window: 200_000, Output: 16_000}, FromCatalog},
		"only a reply":            {Limits{}, Limits{}, Limits{Output: 64_000}, 0, Limits{Output: 64_000}, FromNobody},
		"nobody at all":           {Limits{}, Limits{}, Limits{}, 0, Limits{}, FromNobody},
	} {
		s, _ := newStore(t)
		conn := Connection{Name: "bakery", BaseURL: "https://oven.example", Limits: map[string]Limits{"rye": c.typed}}
		must(t, s.Save(conn))
		must(t, s.SaveListing(conn, Listing{Models: []Model{{ID: "rye", Limits: c.server}}}))
		must(t, s.Learn(conn, "rye", Responses, Found{Output: c.named}))
		l, err := s.Listing(conn)
		must(t, err)
		l.Public = func(string) Public { return Public{Limits: c.public} }
		if m := l.Model(conn, "rye", ""); m.Limits != c.want || m.LimitsFrom != c.from {
			t.Errorf("%s: got %+v from %q", name, m.Limits, m.LimitsFrom)
		}
	}
}

// It says what is tried first. What a refusal or the server's list says counts more.
func TestTheAPIInAPublicList(t *testing.T) {
	no := Found{No: true}
	for name, c := range map[string]struct {
		conn   Connection
		public API
		listed []API
		found  map[API]Found
		want   []API
		from   Source
	}{
		"nobody else says":       {Connection{}, Chat, nil, nil, []API{Chat, Responses, Messages}, FromCatalog},
		"the user does":          {Connection{API: Messages}, Chat, nil, nil, []API{Messages}, FromUser},
		"the server does":        {Connection{}, Chat, []API{Messages}, nil, []API{Messages, Responses, Chat}, FromServer},
		"the server lists some":  {Connection{}, Chat, []API{Responses, Chat}, nil, []API{Responses, Chat, Messages}, FromServer},
		"the server lists all":   {Connection{}, Messages, Order, nil, []API{Messages, Responses, Chat}, FromServer},
		"a turn has shown it":    {Connection{}, Chat, nil, map[API]Found{Chat: no}, []API{Responses, Messages, Chat}, FromRefusal},
		"and took it elsewhere":  {Connection{}, Chat, nil, map[API]Found{Responses: no, Messages: {}}, []API{Messages, Chat, Responses}, FromRefusal},
		"another one is refused": {Connection{}, Chat, nil, map[API]Found{Responses: no}, []API{Chat, Messages, Responses}, FromCatalog},
	} {
		l := Listing{
			Models: []Model{{ID: "rye", APIs: c.listed}}, Found: map[string]map[API]Found{"rye": c.found},
			Public: func(string) Public { return Public{API: c.public} },
		}
		if apis, from := l.APIsFor(c.conn, "rye"); !slices.Equal(apis, c.want) || from != c.from {
			t.Errorf("%s: got %q from %q", name, apis, from)
		}
	}
}

// What answered last is asked first, also if it was once refused.
func TestMoved(t *testing.T) {
	s, _ := newStore(t)
	c := Connection{Name: "bakery", BaseURL: "https://oven.example"}
	must(t, s.Save(c))
	must(t, s.Learn(c, "rye", Responses, Found{Refused: []string{"max"}}))
	for _, to := range []API{Messages, Responses, Messages} {
		from := map[API]API{Messages: Responses, Responses: Messages}[to]
		must(t, s.Moved(c, "rye", []API{from}, to))
		l, err := s.Listing(c)
		must(t, err)
		if m := l.Model(c, "rye", ""); m.API != to || m.APIFrom != FromRefusal {
			t.Errorf("after a move to %s it is %+v", to, m)
		}
		if got := l.Found["rye"][Responses].Refused; len(got) != 1 {
			t.Errorf("the effort is forgotten: %q", got)
		}
	}
}
