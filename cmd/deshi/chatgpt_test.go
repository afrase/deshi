package main

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/afrase/deshi/internal/chatgpt/chatgpttest"
)

// Each run has a key store of its own here, so only one of them can be signed in.
func TestChatGPTOnTheCommandLine(t *testing.T) {
	s := newShop(t)
	o := chatgpttest.New(t)
	if _, said, code := s.run("chatgpt", "status"); code != 0 || !strings.Contains(said, "deshi chatgpt login makes one") {
		t.Errorf("before it: %q, exit %d", said, code)
	}

	bin := t.TempDir() // where the program that opens a browser does nothing
	for _, name := range []string{"open", "xdg-open"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cmd := s.deshi("chatgpt", "login")
	cmd.Env = append(cmd.Env, "PATH="+bin+":"+os.Getenv("PATH"), "DESHI_TEST_OPENAI="+o.URL)
	var out bytes.Buffer
	cmd.Stdout = &out
	errs, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var all strings.Builder
	for lines := bufio.NewScanner(errs); lines.Scan(); {
		all.WriteString(lines.Text() + "\n")
		if strings.HasPrefix(lines.Text(), "https://auth.openai.com/") {
			if err := o.Browser(lines.Text()); err != nil {
				t.Error(err)
			}
		}
	}
	said := all.String()
	if err := cmd.Wait(); err != nil || !strings.HasSuffix(out.String(), "chatgpt: 2 models listed. deshi models chatgpt shows them.\n") {
		t.Errorf("got %q, %q, %v", &out, said, err)
	}
	if strings.Contains(out.String()+said, chatgpttest.Crumb) {
		t.Errorf("a token is in %q, %q", &out, said)
	}
	if out, _, _ := s.run("chatgpt", "status"); out != "chatgpt: signed in, rye@bakery.example\n" {
		t.Errorf("the status is %q", out)
	}
	if out, _, _ := s.run("models", "chatgpt"); !strings.Contains(out, "gardener-1") || strings.Contains(out, "cellar-1") {
		t.Errorf("the models are %q", out)
	}
	for _, args := range [][]string{{"chatgpt"}, {"chatgpt", "login", "a", "b"}} {
		if _, _, code := s.run(args...); code != exitUsage {
			t.Errorf("%q: exit %d", args, code)
		}
	}
}
