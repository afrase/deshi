package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/afrase/deshi/fake"
)

// The same ID works in both modes, including the command printed on exit.
func TestResumeOnScreen(t *testing.T) {
	s := newShop(t, fake.Reply{fake.Text("Fresh bread.")})
	s.connect()
	_, line, code := s.run("-p", "Bake", "--model", "work/baker-1")
	if code != 0 {
		t.Fatal(line)
	}
	id := chatID(t, line)
	t.Setenv("DESHI_HOME", s.home)
	t.Setenv("TERM", "xterm-256color")
	keyboard, terminal := openTerminal(t)
	if err := unix.IoctlSetWinsize(int(terminal.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 80}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var errs bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"--resume", id}, streams{terminal, terminal, &errs})
		_ = terminal.Close() // release the reader on an early exit
	}()
	var screen strings.Builder
	for buf := make([]byte, 4096); !strings.Contains(screen.String(), "Fresh bread."); {
		n, err := keyboard.Read(buf)
		if err != nil {
			t.Fatalf("%v reading the terminal: %q", err, screen.String())
		}
		screen.Write(buf[:n])
	}
	if _, err := keyboard.WriteString("/quit\r"); err != nil {
		t.Fatal(err)
	}
	if code := <-done; code != 0 || !strings.Contains(errs.String(), "deshi --resume "+id) {
		t.Fatalf("exit %d: %s", code, &errs)
	}
}
