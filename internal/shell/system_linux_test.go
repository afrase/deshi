package shell

import (
	"os"
	"os/exec"
	"testing"
	"time"
)

const diskEnv = "DESHI_TEST_DISK"

// smallDisk mounts one of a few megabytes in memory. That takes a mount
// namespace, so the test runs again in one.
func smallDisk(t *testing.T) string {
	t.Helper()
	if dir := os.Getenv(diskEnv); dir != "" {
		return dir
	}
	dir := mkdir(t, "disk")
	mount := `mount -t tmpfs -o size=8m garden "$` + diskEnv + `"`
	inside := func(script string) *exec.Cmd {
		cmd := exec.Command("unshare", "-rm", "sh", "-c", script, os.Args[0])
		cmd.Env = append(os.Environ(), diskEnv+"="+dir)
		return cmd
	}
	if out, err := inside(mount).CombinedOutput(); err != nil {
		t.Skipf("no mount namespace: %v %s", err, out)
	}
	out, err := inside(mount + ` && exec "$0" -test.run=^TestFullDisk$`).CombinedOutput()
	if err != nil {
		t.Fatalf("in the namespace: %v\n%s", err, out)
	}
	t.Skip("passed in its own namespace")
	return ""
}

func TestParseStat(t *testing.T) {
	boot := time.Unix(1000, 0)
	rest := " 0 -1 4194304 1 0 0 0 1 2 0 0 20 0 "
	tests := []struct {
		stat string
		live bool
	}{
		{"42 (bake (rye) 7) S 1 40 39" + rest + "1 0 250 9 9", true},
		{"42 (bake) Z 1 40 39" + rest + "1 0 250 0 0", false},
		{"42 (bake) Z 1 40 39" + rest + "3 0 250 0 0", true}, // only its first thread ended
		{"42 (bake) X 1 40 39" + rest + "0 0 250 0 0", false},
	}
	for _, tt := range tests {
		want := process{pid: 42, group: 40, session: 39, start: time.Unix(1002, 5e8), live: tt.live}
		if got, ok := parseStat(42, []byte(tt.stat), boot); !ok || got != want {
			t.Errorf("%s: %+v, %v", tt.stat, got, ok)
		}
	}
	if _, ok := parseStat(42, []byte("42 (cut"), boot); ok {
		t.Error("half a line was taken")
	}
}
