package shell

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// waiting starts a command that has not begun, and would make the file ran.
func waiting(t *testing.T) (c *Command, ran string) {
	t.Helper()
	spec := testSpec(t, "touch ran")
	c, err := Start(spec)
	if err != nil {
		t.Fatal(err)
	}
	return c, filepath.Join(spec.Dir, "ran")
}

// isGone fails the test if c left a process or a file.
func (c *Command) isGone(t *testing.T, ran string) {
	t.Helper()
	if p, ok := readProcess(c.PID); ok {
		t.Errorf("there still is %+v", p)
	}
	for _, path := range []string{c.spec.Output, ran} {
		if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s is there: %v", filepath.Base(path), err)
		}
	}
}

func TestADroppedCommandNeverRan(t *testing.T) {
	c, ran := waiting(t)
	if p, ok := readProcess(c.PID); !ok || !p.live || !p.start.Equal(c.Started) {
		t.Errorf("before it begins its process is %+v, %v", p, ok)
	}
	c.Drop()
	c.isGone(t, ran)
}

// What closes the pipe is the end of this program, whatever way it ends.
func TestAClosedGateEndsByItself(t *testing.T) {
	c, ran := waiting(t)
	if err := c.gate.Close(); err != nil {
		t.Fatal(err)
	}
	if exit, signal := waitExit(c.PID); exit != 1 || signal != 0 {
		t.Errorf("it ended with %d, signal %d", exit, signal)
	}
	c.Drop()
	c.isGone(t, ran)
}

// Its process can be found and stopped by its record before it begins.
func TestAStoppedGateDoesNotBegin(t *testing.T) {
	c, ran := waiting(t)
	if stuck, err := StopLeftover(c.PID, c.Started, mark); err != nil || len(stuck) > 0 {
		t.Fatalf("stuck %v, %v", stuck, err)
	}
	if err := c.Begin(); err == nil || err.Error() != "bash ended before the command began" {
		t.Errorf("error %v", err)
	}
	c.Drop()
	c.isGone(t, ran)
}

// No other program may hold the end that is written to, or the gate of a
// program that died would wait for that one.
func TestNobodyInheritsTheGate(t *testing.T) {
	c, _ := waiting(t)
	defer c.Drop()
	conn, err := c.gate.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Control(func(fd uintptr) {
		if flags, err := unix.FcntlInt(fd, unix.F_GETFD, 0); err != nil || flags&unix.FD_CLOEXEC == 0 {
			t.Errorf("its flags are %x, %v", flags, err)
		}
	}); err != nil {
		t.Fatal(err)
	}
}

// The time that a command waits for its record is none of its own.
func TestTimeCountsFromBegin(t *testing.T) {
	c, _ := waiting(t)
	began := time.Now()
	if err := c.Begin(); err != nil {
		c.Drop()
		t.Fatal(err)
	}
	if r, _ := c.wait(t); r.How != Ended || r.Exit != 0 || c.began.Before(began) || !tookSince(r, began) {
		t.Errorf("result %+v, counted from %v before it began", r, began.Sub(c.began))
	}
	waitClosed(t, c.Gone())
}

// looks prints what a command can see of how it was started. The process
// ids in it are its own only.
const looks = `last=$_
echo "last $last, name $0, arguments $# $*, flags $-, level $SHLVL, options $SHELLOPTS, $BASHOPTS, input $(cat | wc -c)"
declare -x
declare -f
trap -p
umask
ulimit -a
for fd in /dev/fd/*; do
	[[ -f $fd && -x $fd ]] || echo "$fd is open" # where Linux is emulated, each exec leaves the program's file open
done
for fd in 0 1 2; do [ -r /dev/fd/$fd ] && echo "$fd can be read"; [ -w /dev/fd/$fd ] && echo "$fd can be written"; done
if [ -d /proc/self ]; then
	builtin mapfile -t status </proc/$$/status # another program may see it with the signals that a fork blocks
	for line in "${status[@]}"; do
		case $line in Sig[!Q]* | Shd* | Cap* | NoNewPrivs*) echo "$line" ;; esac
	done
	tr '\0' ' ' </proc/$$/cmdline
	cat /proc/$$/comm
else
	ps -o command= -p $$
	ps -o comm=,nice=,sigmask=,stat= -p $$
fi`

// A command sees nothing of the gate: all is as if bash had been started
// with it at once.
func TestACommandDoesNotSeeTheGate(t *testing.T) {
	file := filepath.Join(t.TempDir(), "startup")
	if err := os.WriteFile(file, []byte("echo read a file; export LOAVES=$((LOAVES + 1))\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, env := range map[string][]string{
		"nothing special":           nil,
		"names that read uses":      {"REPLY=rye", "IFS=:", "TMOUT=7", "_=/usr/local/bin/oven"},
		"a level":                   {"SHLVL=4", "OLDPWD=/usr"},
		"a level that is none":      {"SHLVL=high"},
		"names that no shell knows": {"garden-1=a", "npm.x=b", "EMPTY=", "BREAD=r\xffye\n'\"$x"},
		"startup files":             {"ENV=" + file, "BASH_ENV=" + file, "HOME=" + filepath.Dir(file)},
		"by ssh":                    {"SSH_CLIENT=192.0.2.1 1 2", "HOME=" + filepath.Dir(file)},
		"POSIX mode":                {"POSIXLY_CORRECT="},
		"options":                   {"SHELLOPTS=braceexpand:hashall:pipefail", "BASHOPTS=extglob:nullglob"},
		"no locale":                 {"LC_ALL=xx_XX.UTF-8"},
		"functions": {
			"BASH_FUNC_read%%=() {  echo no\n}", "BASH_FUNC_exec%%=() {  echo no\n}", "BASH_FUNC_bake-rye%%=() {  echo rye;echo salt; }",
		},
	} {
		t.Run(name, func(t *testing.T) {
			spec := testSpec(t, looks)
			spec.Env = append(spec.Env, env...)
			bash, err := findBash(spec.Env, "/bin/bash")
			if err != nil {
				t.Fatal(err)
			}
			atOnce := exec.Command(bash, "-c", looks)
			atOnce.Dir, atOnce.Env = spec.Dir, environment(spec.Env, spec.Dir)
			atOnce.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			out, err := atOnce.CombinedOutput()
			if err != nil {
				t.Fatal(err)
			}

			_, got := startSpec(t, spec).wait(t)
			// What the model gets has other signs for bytes that are no UTF-8.
			got, want := strings.ReplaceAll(got, "\uFFFD", "?"), strings.ToValidUTF8(string(out), "?")
			if got != want || !strings.Contains(got, "name "+bash) {
				t.Errorf("behind the gate\n%s\nand at once\n%s", got, want)
			}
		})
	}
}

// What is just short enough for the gate must be so for the command too: the
// error of Start is the one that is told in words.
func TestTheLongestCommand(t *testing.T) {
	spec := testSpec(t, "")
	short, long := 0, 3<<20
	for long-short > 1 {
		middle := (short + long) / 2
		spec.Command = "true " + strings.Repeat("x", middle)
		c, err := Start(spec)
		if err != nil {
			long = middle
			continue
		}
		c.Drop()
		short = middle
	}
	if short < 100<<10 {
		t.Fatalf("only %d bytes are taken on %s", short, runtime.GOOS)
	}
	spec.Command = "echo " + strings.Repeat("x", short)
	if r, out := startSpec(t, spec).wait(t); r.How != Ended || r.Exit != 0 || !strings.HasPrefix(out, "xxx") {
		t.Errorf("with %d bytes: %+v, output %.200q", short, r, out)
	}
}
