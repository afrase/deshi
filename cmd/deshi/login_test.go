package main

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/afrase/deshi/internal/mcp/mcptest"
)

// The command hands the address to the system's own program as one argument, and
// what a shell would do with it doesn't happen.
func TestLoginOnTheCommandLine(t *testing.T) {
	s := newShop(t)
	journal := mcptest.NewJournal(t)
	web := httptest.NewServer(mcptest.NewGate(mcptest.NewServer(mcptest.Script{}, mcptest.NewJournal(t)), journal, mcptest.Rules{}))
	defer web.Close()
	if err := os.MkdirAll(s.home, 0o700); err != nil {
		t.Fatal(err)
	}
	entry := `{"mcpServers": {"bakery": {"url": "` + web.URL + `/mcp"}}}`
	if err := os.WriteFile(filepath.Join(s.home, "mcp.json"), []byte(entry), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _, code := s.run("mcp", "check"); out != "bakery: needs a sign-in: bakery needs a sign-in. It says: nobody knows\n" || code != 1 {
		t.Errorf("before it: %q, exit %d", out, code)
	}

	// The programs that open a browser are this one, which tells the test.
	bin, opened := t.TempDir(), filepath.Join(t.TempDir(), "opened")
	if err := syscall.Mkfifo(opened, 0o600); err != nil {
		t.Fatal(err)
	}
	pipe, err := os.OpenFile(opened, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pipe.Close() }()
	for _, name := range []string{"open", "xdg-open"} {
		text := "#!/bin/sh\nprintf '%s %s\\n' \"$#\" \"$1\" > '" + opened + "'\n"
		if err := os.WriteFile(filepath.Join(bin, name), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cmd := s.deshi("mcp", "login", "bakery")
	cmd.Env = append(cmd.Env, "PATH="+bin+":"+os.Getenv("PATH"))
	var out strings.Builder
	cmd.Stdout = &out
	errs, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	address := ""
	var said strings.Builder
	for lines := bufio.NewScanner(errs); lines.Scan(); {
		said.WriteString(lines.Text() + "\n")
		if !strings.HasPrefix(lines.Text(), "http://") {
			continue
		}
		address = lines.Text()
		resp, err := http.Get(address)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
	}
	if err := cmd.Wait(); err != nil || out.String() != "bakery: ok, 16 tools\n" {
		t.Errorf("got %q, %q, %v", &out, &said, err)
	}
	if strings.Contains(out.String()+said.String(), mcptest.Crumb) {
		t.Errorf("a token is in %q, %q", &out, &said)
	}
	if journal.Count("code") != 1 {
		t.Errorf("it was asked for %q", journal.Lines())
	}
	got := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(pipe).ReadString('\n')
		got <- line
	}()
	select {
	case line := <-got:
		if line != "1 "+address+"\n" {
			t.Errorf("the browser got %q, and the user %q", line, address)
		}
	case <-time.After(20 * time.Second):
		t.Error("no browser was opened")
	}

	if _, errs, code := s.run("mcp", "logout", "bakery"); errs != "You are signed out of bakery.\n" || code != 0 {
		t.Errorf("the logout: %q, exit %d", errs, code)
	}
	if _, errs, code := s.run("mcp", "login", "mill"); errs != "deshi: there is no server \"mill\"\n" || code != 1 {
		t.Errorf("one that isn't there: %q, exit %d", errs, code)
	}
	for _, args := range [][]string{{"mcp", "login"}, {"mcp", "logout"}, {"mcp", "login", "bakery", "mill"}} {
		if _, errs, code := s.run(args...); code != 2 {
			t.Errorf("%q: %q, exit %d", args, errs, code)
		}
	}
}
