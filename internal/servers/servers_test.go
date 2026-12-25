package servers

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// madeUp is a key as somebody might type it into a file.
const madeUp = "sk-" + "rye-0123456789"

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newStore(t *testing.T) *Store {
	t.Helper()
	return New(filepath.Join(t.TempDir(), "home"), "pantry")
}

func write(t *testing.T, path, text string) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(path), 0o700))
	must(t, os.WriteFile(path, []byte(text), 0o600))
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	must(t, err)
	return string(data)
}

func listed(t *testing.T, s *Store) []Server {
	t.Helper()
	all, err := s.List()
	must(t, err)
	return all
}

// one gives the server of a file that has only that entry.
func one(t *testing.T, f format, entry string) Server {
	t.Helper()
	s := f.read("bakery", "file", json.RawMessage(entry))
	if s.Err != nil && strings.Contains(s.Err.Error(), madeUp) {
		t.Errorf("the key is in the error: %v", s.Err)
	}
	return s
}

func wantServers(t *testing.T, got, want []Server) {
	t.Helper()
	got = slices.Clone(got)
	for i := range got {
		got[i].entry = nil
	}
	if g, w := fmt.Sprintf("%#v", got), fmt.Sprintf("%#v", want); g != w {
		t.Errorf("got  %s\nwant %s", g, w)
	}
}

func wantError(t *testing.T, err error, words string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), words) {
		t.Errorf("got %v, want an error with %q", err, words)
	}
}

func TestSaveAndList(t *testing.T) {
	s := newStore(t)
	if all := listed(t, s); all != nil {
		t.Errorf("no file gave %v", all)
	}
	want := []Server{
		{
			Name: "oven", Kind: Local, Command: "npx", Args: []string{"-y", "<oven>&"}, Off: true, Timeout: 90 * time.Second,
			Env: map[string]string{"HEAT": "${HEAT:-200}", "A": ""},
		},
		{Name: "The garden", Kind: Remote, URL: "https://garden.example/mcp?bed=3", Headers: map[string]string{"Authorization": "Bearer ${GARDEN}"}},
	}
	for i := range want {
		must(t, s.Save(want[i]))
		want[i].Source = s.Path()
	}
	wantServers(t, listed(t, s), want)
	if text, want := read(t, s.Path()), `{
  "mcpServers": {
    "oven": {
      "command": "npx",
      "args": [
        "-y",
        "<oven>&"
      ],
      "env": {
        "A": "",
        "HEAT": "${HEAT:-200}"
      },
      "enabled": false,
      "timeout": 90
    },
    "The garden": {
      "type": "http",
      "url": "https://garden.example/mcp?bed=3",
      "headers": {
        "Authorization": "Bearer ${GARDEN}"
      }
    }
  }
}
`; text != want {
		t.Errorf("got %s", text)
	}
	if info, err := os.Stat(s.Path()); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("got %v, %v", info, err)
	}

	must(t, s.Remove("oven"))
	if got := listed(t, s); len(got) != 1 || got[0].Name != "The garden" {
		t.Errorf("got %+v", got)
	}
	wantError(t, s.Remove("oven"), `no server "oven"`)
}

// Only the changed entry changes, and in it only what is known here.
func TestTheRestStays(t *testing.T) {
	s := newStore(t)
	write(t, s.Path(), `{
  "$schema": "x", "mcpServers": {
    "shed": {"command": 5, "why": "<b>"},
    "oven": {"env": {"Z": "1", "GONE": "2", "A": "3"}, "note": {"b": 1, "a": 2}, "command": "old", "type": "stdio", "enabled": true, "timeout": 5},
    "pond": {"url": "https://pond.example", "type": "streamable-http", "oauth": {"clientId": "carp"}}
  }, "after": [1]}`)
	must(t, os.Chmod(s.Path(), 0o644))
	all := listed(t, s)
	oven, pond := all[1], all[2]
	oven.Command, oven.Timeout, oven.Env = "new", 0, map[string]string{"Z": "9", "A": "3", "B": "4"}
	must(t, s.Save(oven))
	pond.Off = true
	must(t, s.Save(pond))
	want := `{"$schema":"x","mcpServers":{` +
		`"shed":{"command":5,"why":"<b>"},` +
		`"oven":{"env":{"Z":"9","A":"3","B":"4"},"note":{"b":1,"a":2},"command":"new","type":"stdio","enabled":true},` +
		`"pond":{"url":"https://pond.example","type":"streamable-http","oauth":{"clientId":"carp"},"enabled":false}` +
		`},"after":[1]}`
	if got := squeezed(t, s.Path()); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if info, err := os.Stat(s.Path()); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("got %v, %v", info, err)
	}

	// Another kind: what was of the old one goes.
	must(t, s.Save(Server{Name: "oven", Kind: Remote, URL: "https://oven.example"}))
	must(t, s.Save(Server{Name: "shed", Kind: Local, Command: "shed"}))
	want = `{"$schema":"x","mcpServers":{` +
		`"shed":{"command":"shed","why":"<b>"},` +
		`"oven":{"note":{"b":1,"a":2},"type":"http","enabled":true,"url":"https://oven.example"},` +
		`"pond":{"url":"https://pond.example","type":"streamable-http","oauth":{"clientId":"carp"},"enabled":false}` +
		`},"after":[1]}`
	if got := squeezed(t, s.Path()); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// Whoever mends an entry sees what else is in it, and loses nothing unseen.
func TestAnEntryIsMended(t *testing.T) {
	s := newStore(t)
	save := func(server Server) error {
		server.Err = nil
		return s.Save(server)
	}
	write(t, s.Path(), `{"mcpServers": {
    "bakery": {"type": "sse", "url": "https://a.example", "headers": {"X-Key": "${KEY}"}, "oauth": {"clientId": 7}},
    "garden": {"command": "garden", "args": ["-n", 3], "env": {"KEY": "rye", "PORT": 8080, "GONE": null}, "timeout": 60},
    "mill": {"command": "mill", "args": "--stone", "env": ["A=b"], "enabled": "no"},
    "shop": {"type": "http", "url": "https://a.example", "command": "shop", "env": {"KEY": "oat"}},
    "well": {"command": "well", "url": "https://a.example", "headers": 5}
  }}`)
	all := listed(t, s)
	bakery, garden, mill, shop, well := all[0], all[1], all[2], all[3], all[4]
	wantError(t, bakery.Err, "MCP has given up")
	wantError(t, bakery.Err, "; in its oauth: its clientId has to be a text")
	wantError(t, garden.Err, "item 2 of its args has to be a text; the value of PORT in its env has to be a text; the value of GONE")
	wantError(t, mill.Err, "its args has to be a list of texts; its env has to be an object with texts; its enabled")
	if bakery.Kind != "" || garden.Timeout != time.Minute || !slices.Equal(mill.Args, []string{"--stone"}) {
		t.Errorf("got %+v", all)
	}
	bakery.Kind = Remote
	must(t, save(bakery))
	must(t, save(garden))
	wantError(t, save(mill), `the server "mill" can't be saved: the env in its entry can't be read and would be lost`)
	mill.Env = map[string]string{"A": "b"}
	must(t, save(mill))
	shop.Off = true
	must(t, save(shop))
	must(t, save(well))
	want := `{"mcpServers":{` +
		`"bakery":{"type":"http","url":"https://a.example","headers":{"X-Key":"${KEY}"},"oauth":{"clientId":"7"}},` +
		`"garden":{"command":"garden","args":["-n","3"],"env":{"KEY":"rye","PORT":"8080","GONE":""},"timeout":60},` +
		`"mill":{"command":"mill","args":["--stone"],"env":{"A":"b"}},` +
		`"shop":{"type":"http","url":"https://a.example","command":"shop","env":{"KEY":"oat"},"enabled":false},` +
		`"well":{"command":"well","url":"https://a.example","headers":5}}}`
	if got := squeezed(t, s.Path()); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// An entry can be changed as it is written, with what isn't known here.
func TestEntryAsJSON(t *testing.T) {
	s := newStore(t)
	write(t, s.Path(), `{"mcpServers": {"shed": {"command": 5, "why": "<b>"}, "oven": {"command": "oven", "note": 1}}, "after": [1]}`)
	if got := string(listed(t, s)[0].Entry()); got != "{\n  \"command\": 5,\n  \"why\": \"<b>\"\n}" {
		t.Errorf("got %s", got)
	}
	if got := (Server{}).Entry(); got != nil {
		t.Errorf("of no file: %s", got)
	}
	must(t, s.SaveEntry("shed", json.RawMessage(`{"command": "shed", "since": "<May>"}`)))
	must(t, s.SaveEntry("pond", json.RawMessage(`{"url": "https://pond.example", "enabled": false}`)))
	want := `{"mcpServers":{"shed":{"command":"shed","since":"<May>"},"oven":{"command":"oven","note":1},` +
		`"pond":{"url":"https://pond.example","enabled":false}},"after":[1]}`
	if got := squeezed(t, s.Path()); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	for entry, words := range map[string]string{
		"":                          "line 1 is not JSON",
		"{\n\"command\": oven}":     `the server "oven" can't be saved: line 2 is not JSON`,
		`["oven"]`:                  "its entry is not a JSON object",
		`{"command": ""}`:           "it has no command",
		`{"command": "a"} {}`:       "line 1 is not JSON",
		`{"url": "` + madeUp + `"}`: "has to begin with https://",
	} {
		wantError(t, s.SaveEntry("oven", json.RawMessage(entry)), words)
	}
	wantError(t, s.SaveEntry("pantry", json.RawMessage(`{"command": "a"}`)), "is taken by the program itself")
	if got := squeezed(t, s.Path()); got != want {
		t.Errorf("then  %s", got)
	}
}

// squeezed is a file without its white space.
func squeezed(t *testing.T, path string) string {
	t.Helper()
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	must(t, enc.Encode(json.RawMessage(read(t, path))))
	return strings.TrimSpace(b.String())
}

func TestBrokenFile(t *testing.T) {
	for text, words := range map[string]string{
		"{\n\"mcpServers\": {\n\"a\": }}":    "line 3 is not JSON",
		"":                                   "line 1 is not JSON",
		"[]":                                 "not a JSON object",
		"null":                               "not a JSON object",
		`{"mcpServers": ["` + madeUp + `"]}`: `"mcpServers" in it is not`,
		`{"a": "` + strings.Repeat("x", maxOwn) + `"}`: "larger than",
		`{"garden": {"command": "garden"}}`:            `have to be in an object "mcpServers"`,
		`{"servers": {"garden": {"url": "x"}}}`:        `have to be in an object "mcpServers"`,
	} {
		s := newStore(t)
		write(t, s.Path(), text)
		_, err := s.List()
		for name, err := range map[string]error{
			"list": err, "save": s.Save(Server{Name: "oven", Kind: Local, Command: "oven"}), "remove": s.Remove("a"),
		} {
			wantError(t, err, words)
			if err != nil && (!strings.Contains(err.Error(), s.Path()) || strings.Contains(err.Error(), madeUp)) {
				t.Errorf("%s: %v", name, err)
			}
		}
		if got := read(t, s.Path()); got != text {
			t.Errorf("%.40q is now %.40q", text, got)
		}
	}
	for _, text := range []string{"{}", `{"mcpServers": null}`, `{"hooks": {"a": {}}, "servers": 2}`, `{"mcpServers": {}, "garden": {"command": "garden"}}`, "\xef\xbb\xbf{}"} {
		s := newStore(t)
		write(t, s.Path(), text)
		if all := listed(t, s); all != nil {
			t.Errorf("%q gave %v", text, all)
		}
	}
	s := newStore(t)
	must(t, os.MkdirAll(s.Path(), 0o700))
	if _, err := s.List(); err == nil {
		t.Error("a folder was read")
	}
}

func TestLinkedFile(t *testing.T) {
	s := newStore(t)
	target := filepath.Join(t.TempDir(), "kept", "servers.json")
	write(t, target, `{"mcpServers": {}}`)
	must(t, os.MkdirAll(s.home, 0o700))
	must(t, os.Symlink(target, s.Path()))
	must(t, s.Save(Server{Name: "oven", Kind: Local, Command: "oven"}))
	if info, err := os.Lstat(s.Path()); err != nil || info.Mode().Type() != os.ModeSymlink || !strings.Contains(read(t, target), "oven") {
		t.Errorf("the link is now %v, %v", info, err)
	}

	// What it leads to may come back, and must not be hidden then.
	must(t, os.Rename(target, target+".away"))
	_, err := s.List()
	wantError(t, err, "it is a link to nothing")
	wantError(t, s.Save(Server{Name: "mill", Kind: Local, Command: "mill"}), "it is a link to nothing")
	must(t, os.Rename(target+".away", target))
	if all := listed(t, s); len(all) != 1 || all[0].Name != "oven" {
		t.Errorf("then there is %+v", all)
	}
}

func TestEntries(t *testing.T) {
	for entry, want := range map[string]Server{
		`{"command": "oven"}`:                                        {Kind: Local, Command: "oven"},
		`{"command": "oven", "url": "https://oven.example"}`:         {Kind: Local, Command: "oven"},
		`{"url": "https://oven.example", "args": 5}`:                 {Kind: Remote, URL: "https://oven.example"},
		`{"type": "http", "url": "${OVEN}/mcp", "command": "x"}`:     {Kind: Remote, URL: "${OVEN}/mcp"},
		`{"type": "stdio", "command": "a b", "args": [], "env": {}}`: {Kind: Local, Command: "a b"},
		`{"type": null, "command": "oven", "args": null, "env": null, "enabled": null, "timeout": null}`: {
			Kind: Local, Command: "oven",
		},
		`{"command": "first", "command": "oven", "Command": "not this", "ENV": {"A": "b"}}`: {Kind: Local, Command: "oven"},
		`{"command": "oven", "enabled": false, "timeout": 0.5}`:                             {Kind: Local, Command: "oven", Off: true, Timeout: time.Second / 2},
	} {
		want.Name, want.Source = "bakery", "file"
		wantServers(t, []Server{one(t, ownFormat, entry)}, []Server{want})
	}
	key := `"` + madeUp + `"`
	for entry, words := range map[string]string{
		key:                "not a JSON object",
		`{}`:               "no command",
		`{"command": " "}`: "no command",
		`{"type": "http"}`: "no url",
		`{"type": "sse", "url": "https://a.example"}`: `"sse", which MCP has given up`,
		`{"type": "ws", "url": "wss://a.example"}`:    `the type "ws" is not known`,
		`{"type": 5}`:                                                            "its type has to be a text",
		`{"command": ["oven"]}`:                                                  "its command has to be a text",
		`{"command": "a\u0000b"}`:                                                "null character",
		`{"command": "a", "args": ` + key + `}`:                                  "its args has to be a list",
		`{"command": "a", "args": ["b", 0123]}`:                                  "not a JSON object",
		`{"command": "a", "args": ["b", 123456]}`:                                "item 2 of its args",
		`{"command": "a", "args": ["b\u0000"]}`:                                  "null character",
		`{"command": "a", "env": [` + key + `]}`:                                 "its env has to be an object",
		`{"command": "a", "env": {"K": 123456}}`:                                 "the value of K in its env has to be a text",
		`{"command": "a", "env": {"K=": "b"}}`:                                   "can't be a variable's name",
		`{"command": "a", "env": {"K": "` + madeUp + `\u0000"}}`:                 "the value of K in env",
		`{"command": "a", "enabled": ` + key + `}`:                               "its enabled has to be true or false",
		`{"command": "a", "timeout": ` + key + `}`:                               "its timeout has to be a number",
		`{"command": "a", "timeout": -1}`:                                        "between 0 and 3600, in seconds",
		`{"command": "a", "timeout": 600000}`:                                    "between 0 and 3600, in seconds",
		`{"command": "a", "timeout": 1e300}`:                                     "between 0 and 3600, in seconds",
		`{"url": "oven.example/` + madeUp + `"}`:                                 "has to begin with https://",
		`{"url": "https://oven.example:` + madeUp + `/"}`:                        "can't be read",
		`{"url": "file:///etc/passwd"}`:                                          "has to begin with https://",
		`{"url": "https://a.example", "headers": {"a b": "c"}}`:                  "can't be a header's name",
		`{"url": "https://a.example", "headers": {"A": "` + madeUp + `\nB: c"}}`: "the value of the header A",
	} {
		s := one(t, ownFormat, entry)
		wantError(t, s.Err, words)
		if s.Err != nil && strings.Contains(s.Err.Error(), "123456") {
			t.Errorf("a value is in the error: %v", s.Err)
		}
	}
}

func TestProjectTimeout(t *testing.T) {
	for n, want := range map[string]time.Duration{"600000": 10 * time.Minute, "999": 0, "-5": 0, "1e300": time.Hour, "1500": 1500 * time.Millisecond} {
		if s := one(t, projectFormat, `{"command": "a", "timeout": `+n+`}`); s.Err != nil || s.Timeout != want {
			t.Errorf("%s gave %v, %v", n, s.Timeout, s.Err)
		}
	}
}

func TestNames(t *testing.T) {
	s := newStore(t)
	for _, name := range []string{"oven", "_a", "9", "The Oven v1.2", "Oven", "pantry2", strings.Repeat("x", 64)} {
		must(t, s.Save(Server{Name: name, Kind: Local, Command: "a"}))
	}
	bad := []string{"", " a", "a ", "-a", "a\nb", "a:b", "a/b", "Bäckerei", "</note>", strings.Repeat("x", 65), "pantry", "Pantry", "pan-try", "PAN_TRY."}
	entries := map[string]any{"oven": map[string]string{"command": "a"}}
	for _, name := range bad {
		if err := s.Save(Server{Name: name, Kind: Local, Command: "a"}); err == nil || len(err.Error()) > 300 {
			t.Errorf("%q: %v", name, err)
		}
		entries[name] = entries["oven"]
	}
	if n := len(listed(t, s)); n != 7 {
		t.Errorf("there are %d servers", n)
	}

	// Written by hand they hide no other, and can be removed.
	raw, err := json.Marshal(map[string]any{"mcpServers": entries})
	must(t, err)
	write(t, s.Path(), string(raw))
	for _, server := range listed(t, s) {
		if (server.Err == nil) != (server.Name == "oven") {
			t.Errorf("%q: %v", server.Name, server.Err)
		}
	}
	for _, name := range bad {
		must(t, s.Remove(name))
	}
	if n := len(listed(t, s)); n != 1 {
		t.Errorf("there are %d servers", n)
	}
}

func TestNotSaved(t *testing.T) {
	s := newStore(t)
	filled, err := Server{Name: "a", Kind: Local, Command: "${A}"}.Fill([]string{"A=" + madeUp})
	must(t, err)
	for words, server := range map[string]Server{
		"filled in":        filled,
		"no url":           {Kind: Local, Command: "a", URL: "https://a.example"},
		"no command, args": {Kind: Remote, URL: "https://a.example", Env: map[string]string{"A": "b"}},
		"is not known":     {Command: "a"},
		"its timeout":      {Kind: Local, Command: "a", Timeout: 2 * time.Hour},
	} {
		server.Name = "a"
		wantError(t, s.Save(server), words)
	}
	if _, err := os.Stat(s.Path()); err == nil {
		t.Error("a file was made")
	}
}

// The last of two with one name counts, as for others that read the file.
func TestTwice(t *testing.T) {
	s := newStore(t)
	write(t, s.Path(), `{"mcpServers": {"oven": {"command": "first"}, "a": {"command": "a"}, "oven": {"command": "last"}}}`)
	all := listed(t, s)
	if len(all) != 2 || all[0].Command != "last" {
		t.Errorf("got %+v", all)
	}
	must(t, s.Remove("oven"))
	if all := listed(t, s); len(all) != 1 || all[0].Name != "a" {
		t.Errorf("got %+v", all)
	}
}

func TestTwoPrograms(t *testing.T) {
	s := newStore(t)
	const programs, each = 8, 5
	errs := make(chan error, programs)
	for p := range programs {
		go func() {
			own := New(s.home)
			errs <- func() error {
				for i := range each {
					server := Server{Name: fmt.Sprintf("s%d-%d", p, i), Kind: Local, Command: "a", Source: own.Path()}
					if err := own.Save(server); err != nil {
						return err
					}
					if err := own.KeepTools(server, Tools{Tools: []Tool{{Name: "bake"}}}); err != nil {
						return err
					}
					if _, err := own.List(); err != nil {
						return err
					}
				}
				return nil
			}()
		}()
	}
	for range programs {
		must(t, <-errs)
	}
	all := listed(t, s)
	if len(all) != programs*each {
		t.Errorf("there are %d servers", len(all))
	}
	kept, err := s.Tools(all)
	must(t, err)
	for i, tools := range kept {
		if tools == nil {
			t.Errorf("the tools of %s are gone", all[i].Name)
		}
	}
}

func TestTurn(t *testing.T) {
	s := newStore(t)
	write(t, s.Path(), `{"mcpServers":{"oven":{"command":"oven","doors":2},"bad":{"url":7},"list":[]}}`)
	must(t, s.Turn("oven", false))
	must(t, s.Turn("bad", false))
	if got := squeezed(t, s.Path()); got != `{"mcpServers":{"oven":{"command":"oven","doors":2,"enabled":false},"bad":{"url":7,"enabled":false},"list":[]}}` {
		t.Errorf("off: %s", got)
	}
	if all := listed(t, s); !all[0].Off {
		t.Errorf("got %+v", all[0])
	}
	must(t, s.Turn("oven", true))
	must(t, s.Turn("oven", true))
	if got := squeezed(t, s.Path()); got != `{"mcpServers":{"oven":{"command":"oven","doors":2},"bad":{"url":7,"enabled":false},"list":[]}}` {
		t.Errorf("on again: %s", got)
	}
	wantError(t, s.Turn("mill", true), `there is no server "mill"`)
	wantError(t, s.Turn("list", true), `the entry of the server "list" is not a JSON object`)
}

func TestAlike(t *testing.T) {
	if !Alike("Garden-Shop", "garden_shop") || Alike("garden", "gardens") {
		t.Error("names are not told apart as they should be")
	}
}

func TestRuns(t *testing.T) {
	oven := Server{Name: "oven", Kind: Local, Command: "oven", Args: []string{"-hot"}, Env: map[string]string{"KEY": "a"}, URL: "u", Headers: map[string]string{"X": "a"}}
	same := oven
	same.Timeout, same.Args = time.Second, slices.Clone(oven.Args)
	if !oven.Runs(same) {
		t.Error("another timeout is another server")
	}
	for name, change := range map[string]func(*Server){
		"source":    func(s *Server) { s.Source = "x" },
		"kind":      func(s *Server) { s.Kind = Remote },
		"command":   func(s *Server) { s.Command = "x" },
		"arguments": func(s *Server) { s.Args = nil },
		"env":       func(s *Server) { s.Env = map[string]string{"KEY": "b"} },
		"url":       func(s *Server) { s.URL = "x" },
		"headers":   func(s *Server) { s.Headers = map[string]string{"X": "b"} },
		"error":     func(s *Server) { s.Err = errTimeout },
	} {
		other := oven
		change(&other)
		if oven.Runs(other) {
			t.Errorf("another %s is the same server", name)
		}
	}
}
