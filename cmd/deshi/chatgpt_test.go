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
	if _, said, code := s.run("chatgpt", "status"); code != 0 || !strings.Contains(said, "To do so: deshi chatgpt login") {
		t.Errorf("before it: %q, exit %d", said, code)
	}

	out, said, err := s.signIn(o)
	if err != nil || !strings.HasSuffix(out, "It has 2 models. To see them: deshi models chatgpt\n") {
		t.Errorf("got %q, %q, %v", out, said, err)
	}
	if strings.Contains(out+said, chatgpttest.Crumb) {
		t.Errorf("a token is in %q, %q", out, said)
	}
	if out, _, _ := s.run("chatgpt", "status"); out != "chatgpt: signed in, rye@bakery.example\n" {
		t.Errorf("the status is %q", out)
	}
	if out, _, _ := s.run("models", "chatgpt"); !strings.Contains(out, "gardener-1") || strings.Contains(out, "cellar-1") {
		t.Errorf("the models are %q", out)
	}
	cmd := s.deshi("chatgpt", "logout")
	cmd.Env = append(cmd.Env, "DESHI_TEST_OPENAI="+o.URL)
	if said, _ := cmd.CombinedOutput(); string(said) != "You are signed out of ChatGPT.\n" {
		t.Errorf("the logout says %q", said)
	}
	for _, args := range [][]string{{"chatgpt"}, {"chatgpt", "login", "a", "b"}} {
		if _, _, code := s.run(args...); code != exitUsage {
			t.Errorf("%q: exit %d", args, code)
		}
	}
}

// Without a key store the tokens end with the program. OpenAI must not go on listing them.
func TestChatGPTLoginThatIsNotKept(t *testing.T) {
	s := newShop(t)
	o := chatgpttest.New(t)
	if _, said, err := s.signIn(o, "DESHI_TEST_NO_KEYS=yes"); err == nil || !strings.Contains(said, "no key store") || o.Count("revoke") != 1 {
		t.Errorf("got %q, %v, revoked %d times", said, err, o.Count("revoke"))
	}
}

// signIn runs the command with a user in the browser.
func (s *shop) signIn(o *chatgpttest.OpenAI, env ...string) (out, said string, err error) {
	s.t.Helper()
	bin := s.t.TempDir() // where the program that opens a browser does nothing
	for _, name := range []string{"open", "xdg-open"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), 0o700); err != nil {
			s.t.Fatal(err)
		}
	}
	cmd := s.deshi("chatgpt", "login")
	cmd.Env = append(cmd.Env, "PATH="+bin+":"+os.Getenv("PATH"), "DESHI_TEST_OPENAI="+o.URL)
	cmd.Env = append(cmd.Env, env...)
	var printed bytes.Buffer
	cmd.Stdout = &printed
	errs, err := cmd.StderrPipe()
	if err != nil {
		s.t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	var all strings.Builder
	for lines := bufio.NewScanner(errs); lines.Scan(); {
		all.WriteString(lines.Text() + "\n")
		if strings.HasPrefix(lines.Text(), "https://auth.openai.com/") {
			if err := o.Browser(lines.Text()); err != nil {
				s.t.Error(err)
			}
		}
	}
	err = cmd.Wait()
	return printed.String(), all.String(), err
}
