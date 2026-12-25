package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/mcp/mcptest"
)

// serves writes a file with a server that is a program, and more entries.
func (s *shop) serves(path, name string, script mcptest.Script, more string) *mcptest.Journal {
	s.t.Helper()
	journal := mcptest.NewJournal(s.t)
	script.Journal = journal.Address
	program, env := script.Command(s.t)
	entry := map[string]any{"command": program, "args": []string{"--key", secret}, "env": map[string]string{}}
	for _, e := range env {
		variable, value, _ := strings.Cut(e, "=")
		entry["env"].(map[string]string)[variable] = value
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		s.t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"mcpServers": {"`+name+`": `+string(raw)+more+`}}`), 0o600); err != nil {
		s.t.Fatal(err)
	}
	return journal
}

func TestServersOnTheCommandLine(t *testing.T) {
	s := newShop(t, fake.Reply{fake.Call{Tool: "mcp", Arguments: `{"server":"bakery","tool":"echo","arguments":{"text":"rye"}}`}}, fake.Reply{fake.Text("Rye.")})
	if out, errs, code := s.run("mcp", "list"); out != "" || !strings.HasPrefix(errs, "There is no MCP server yet") || code != 0 {
		t.Errorf("without any: %q, %q, exit %d", out, errs, code)
	}
	file := filepath.Join(s.home, "mcp.json")
	journal := s.serves(file, "bakery", mcptest.Script{}, `, "far": {"url": "http://127.0.0.1:1/mcp?key=`+secret+`"}, "off": {"command": "x", "enabled": false}`)
	s.serves(filepath.Join(s.folder, ".mcp.json"), "garden", mcptest.Script{Exit: 2, Weep: "no rain"}, "")
	folder, err := filepath.EvalSymlinks(s.folder)
	if err != nil {
		t.Fatal(err)
	}
	self, _ := os.Executable()
	out, errs, code := s.run("mcp", "list")
	want := "bakery\n  program: " + self + " ...\n  from: " + file + "\n  state: on, never reached\n" +
		"far\n  address: http://127.0.0.1:1/mcp\n  from: " + file + "\n  state: on, never reached\n" +
		"garden\n  program: " + self + " ...\n  from: " + filepath.Join(folder, ".mcp.json") + "\n  state: on, never reached\n" +
		"off\n  program: x\n  from: " + file + "\n  state: off\n"
	if out != want || code != 0 {
		t.Errorf("the list is\n%s%s, exit %d", out, errs, code)
	}
	if lines := journal.Lines(); lines != nil {
		t.Errorf("the list asked for %q", lines)
	}
	out, errs, code = s.run("mcp", "check")
	lines := strings.Split(out, "\n")
	if len(lines) != 5 || lines[0] != "bakery: ok, 16 tools" || !strings.HasPrefix(lines[1], "far: failed: far can't be reached: ") ||
		lines[2] != "garden: failed: garden did not start: it ended with exit code 2. It last wrote: no rain" || lines[3] != "off: off" ||
		errs != "deshi: 2 servers can't be used\n" || code != 1 {
		t.Errorf("the check says\n%s%s, exit %d", out, errs, code)
	}
	if out, errs, code = s.run("mcp", "check", "bakery"); out != "bakery: ok, 16 tools\n" || code != 0 {
		t.Errorf("of one: %q, %q, exit %d", out, errs, code)
	}
	if _, errs, code = s.run("mcp", "check", "mill"); errs != "deshi: there is no server \"mill\"\n" || code != 1 {
		t.Errorf("of one that isn't there: %q, exit %d", errs, code)
	}
	if out, _, _ = s.run("mcp", "list"); !strings.Contains(out, "state: on, 16 tools when it was last reached") {
		t.Errorf("then the list is\n%s", out)
	}
	for _, args := range [][]string{{"mcp"}, {"mcp", "add"}, {"mcp", "list", "bakery"}, {"mcp", "check", "bakery", "mill"}} {
		if _, errs, code := s.run(args...); code != 2 {
			t.Errorf("%q: %q, exit %d", args, errs, code)
		}
	}

	// A prompt uses them, and leaves none behind.
	s.connect()
	before := journal.Count("start")
	if out, errs, code = s.run("-p", "Bake", "--model", "work/baker-1"); out != "Rye.\n" || code != 0 {
		t.Errorf("the prompt says %q, %q, exit %d", out, errs, code)
	}
	if journal.Count("echo rye") != 1 || journal.Count("start") != before+1 || journal.Count("no more input") != before+1 {
		t.Errorf("the server was asked %q", journal.Lines())
	}
}
