package engine

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/shell"
)

// Where TestCrashHelper is held for good: the process of its command is there,
// and its record is not yet written, or just was.
const (
	beforeRecord = "before the record"
	afterRecord  = "after the record"
)

// asCommandStarts gives a Config.Env that calls do as the first command of a
// chat is about to start.
func asCommandStarts(do func()) func(string) []string {
	asked := 0
	return func(session string) []string {
		if session != "" {
			asked++
			if asked == 2 { // the first is for the request
				do()
			}
		}
		return os.Environ()
	}
}

// holdsAt stops the session's goroutine at one of these points, and says so.
func holdsAt(point string, sessions <-chan *Session) func(string) []string {
	return asCommandStarts(func() {
		s := <-sessions
		if point == beforeRecord {
			held := make(chan struct{})
			go s.do(func() {
				close(held)
				_, _ = fmt.Fprintln(os.Stdout, "chat", s.id)
				select {}
			})
			<-held
			return
		}
		s.live.mu.Lock() // add needs it, right after the record is written
		go func() {
			for !strings.Contains(readFile(filepath.Join(s.dir, "log.jsonl")), `"k":"command"`) {
				time.Sleep(time.Millisecond)
			}
			_, _ = fmt.Fprintln(os.Stdout, "chat", s.id)
		}()
	})
}

func readFile(path string) string {
	data, _ := os.ReadFile(path) // it may not be there yet
	return string(data)
}

// soon waits until done says yes.
func soon(t *testing.T, what string, done func() bool) {
	t.Helper()
	for until := time.Now().Add(20 * time.Second); !done(); time.Sleep(time.Millisecond) {
		if time.Now().After(until) {
			t.Errorf("this never came: %s", what)
			return
		}
	}
}

func neverRan(t *testing.T, folder string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(folder, "ran")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the command ran: %v", err)
	}
}

// A program that is killed between the start of a command's process and the
// moment it may begin leaves nothing that runs, now or later.
func TestACommandDoesNotOutrunItsRecord(t *testing.T) {
	for point, want := range map[string]string{
		beforeRecord: "\nresult c1 not run [not run: the program was closed]\nend interrupted",
		afterRecord:  "\ncommand\nresult c1 unknown " + shell.CutOff + "\nend interrupted",
	} {
		t.Run(point, func(t *testing.T) {
			folder := t.TempDir()
			b := newBakery(
				t, func(c *Config) { c.Home = filepath.Join(folder, "home") },
				fake.Reply{fake.Command{Command: "touch ran"}}, fake.Reply{fake.Text("Nothing ran.")},
			)
			b.tellKey("OVEN_KEY")
			id, crash, helper := b.crashes(folder, point)

			var pid int
			soon(t, "the process of the command", func() bool {
				out, _ := exec.Command("pgrep", "-P", strconv.Itoa(helper)).Output()
				pid, _ = strconv.Atoi(strings.TrimSpace(string(out)))
				return pid != 0
			})
			if pid == 0 {
				return
			}
			crash()
			soon(t, "the end of that process", func() bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) })
			neverRan(t, folder)

			s, err := b.Open(t.Context(), id)
			b.must(err)
			c := b.watch(s)
			c.say("What now?")
			c.ends(2)
			if got := told(c.closeAndCompare()); !strings.Contains(got, want) {
				t.Errorf("no %q in\n%s", want, got)
			}
			neverRan(t, folder)
		})
	}
}

// What happens while the process of a command waits for its record.
func TestACommandThatMayNotBegin(t *testing.T) {
	for name, tt := range map[string]struct {
		meanwhile func(*bakery, *chat)
		how, want string
	}{
		"the user presses Stop": {
			func(_ *bakery, c *chat) { c.halt(log.EndStopped, nil) },
			"stopped", "reply tool_use\nresult c1 not run [not run: the user pressed Stop]\nend stopped",
		},
		"the program is closed": {
			func(_ *bakery, c *chat) { c.halt(log.EndInterrupted, nil) },
			"interrupted", "reply tool_use\nresult c1 not run [not run: the program was closed]\nend interrupted",
		},
		"the log can't be written": {
			func(b *bakery, c *chat) { b.must(c.log.Close()) }, "failed", "",
		},
	} {
		t.Run(name, func(t *testing.T) {
			var c *chat
			var b *bakery
			b = newBakery(t, func(config *Config) {
				config.Env = asCommandStarts(func() {
					held := make(chan struct{})
					go c.do(func() {
						close(held)
						soon(t, "the start of the command", func() bool {
							_, err := os.Stat(filepath.Join(c.dir, "out", "c1.txt"))
							return err == nil
						})
						tt.meanwhile(b, c)
					})
					<-held
				})
			}, fake.Reply{fake.Command{Command: "touch ran"}}, fake.Reply{fake.Text("Yes.")})
			c = b.create()
			c.say("Bake")
			if end := c.ends(1); end.How != tt.how {
				t.Errorf("it ended as %+v, %v", end, end.Error)
			}
			if _, err := os.Stat(filepath.Join(c.dir, "out", "c1.txt")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("its output file is left: %v", err)
			}
			c.say("And now?")
			c.ends(2)
			if got := told(c.closeAndCompare()); !strings.Contains(got, tt.want) || strings.Contains(got, "\ncommand") {
				t.Errorf("no %q in\n%s", tt.want, got)
			}
			neverRan(t, b.folder)
		})
	}
}
