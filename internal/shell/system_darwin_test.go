package shell

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// smallDisk mounts a disk image of a few megabytes.
func smallDisk(t *testing.T) string {
	t.Helper()
	image, dir := filepath.Join(t.TempDir(), "garden.dmg"), mkdir(t, "disk")
	for _, args := range [][]string{
		{"create", "-quiet", "-size", "8m", "-fs", "HFS+", "-volname", "garden", image},
		{"attach", "-quiet", "-nobrowse", "-mountpoint", dir, image},
	} {
		if out, err := exec.Command("hdiutil", args...).CombinedOutput(); err != nil {
			t.Skipf("no disk image: %v %s", err, out)
		}
	}
	t.Cleanup(func() {
		if out, err := exec.Command("hdiutil", "detach", "-quiet", "-force", dir).CombinedOutput(); err != nil {
			t.Errorf("detach: %v %s", err, out)
		}
	})
	return dir
}
