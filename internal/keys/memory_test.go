package keys

import (
	"path/filepath"
	"testing"
)

// The test subprocess registers DESHI_HOME as given. The CLI passes its
// absolute path to the harness. Check the backend without ever using it.
func TestCommandHome(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	for _, home := range []string{dir, dir + "/", "home", "./home/"} {
		absolute, err := filepath.Abs(home)
		if err != nil {
			t.Fatal(err)
		}
		m := &Memory{}
		release := m.UseForHome(home)
		if ForHome(absolute).backend != m {
			t.Errorf("the command would use the system store for %q", home)
		}
		release()
		if ForHome(absolute).backend == m {
			t.Errorf("the command kept the store for %q", home)
		}
	}
}
