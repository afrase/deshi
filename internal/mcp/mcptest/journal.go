package mcptest

import (
	"bufio"
	"fmt"
	"net"
	"slices"
	"sync"
	"testing"
	"time"
)

// Journal has what servers write down of what they are asked, a line for each
// thing. A server in another process waits until its line is there, so whatever
// it answered was written down before.
type Journal struct {
	Address string

	mu    sync.Mutex
	lines []string
	more  chan struct{} // closed and made anew with each line
}

// NewJournal opens one that is closed with the test.
func NewJournal(tb testing.TB) *Journal {
	tb.Helper()
	l, err := (&net.ListenConfig{}).Listen(tb.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = l.Close() })
	j := &Journal{Address: l.Addr().String(), more: make(chan struct{})}
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go j.read(conn)
		}
	}()
	return j
}

func (j *Journal) read(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	for lines := bufio.NewScanner(conn); lines.Scan(); {
		j.write(lines.Text())
		if _, err := conn.Write([]byte{'\n'}); err != nil {
			return
		}
	}
}

func (j *Journal) write(line string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.lines = append(j.lines, line)
	close(j.more)
	j.more = make(chan struct{})
}

// Lines gives all that is written.
func (j *Journal) Lines() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return slices.Clone(j.lines)
}

// Count says how often a line was written.
func (j *Journal) Count(line string) int {
	n := 0
	for _, l := range j.Lines() {
		if l == line {
			n++
		}
	}
	return n
}

// Wait returns when a line was written so many times. The test has failed if it
// takes too long. It may be called in any goroutine.
func (j *Journal) Wait(tb testing.TB, line string, times int) {
	tb.Helper()
	timeout := time.After(30 * time.Second)
	for {
		j.mu.Lock()
		more := j.more
		j.mu.Unlock()
		if j.Count(line) >= times {
			return
		}
		select {
		case <-more:
		case <-timeout:
			tb.Errorf("%q was not written %d times: %q", line, times, j.Lines())
			return
		}
	}
}

// remote gives what writes to a journal in another process.
func remote(address string) (func(line string), error) {
	conn, err := (&net.Dialer{}).Dial("tcp", address)
	if err != nil {
		return nil, err
	}
	var mu sync.Mutex
	done := bufio.NewReader(conn)
	return func(line string) {
		mu.Lock()
		defer mu.Unlock()
		if _, err := fmt.Fprintln(conn, line); err == nil {
			_, _ = done.ReadByte()
		}
	}, nil
}
