package shell

import (
	"errors"
	"slices"
	"testing"

	"golang.org/x/sys/unix"
)

// A look at the process table that fails first must not cost a program its
// polite signal. No real process is signalled here.
func TestEndAsksAfterAFailedLook(t *testing.T) {
	var sent []unix.Signal
	signal = func(_ int, s unix.Signal) error {
		sent = append(sent, s)
		return nil
	}
	t.Cleanup(func() { signal = unix.Kill })

	looks := 0
	left := end(func() ([]process, error) {
		looks++
		switch {
		case looks <= 2:
			return nil, errors.New("no table")
		case len(sent) == 0:
			return []process{{pid: 100, group: 100, session: 100, live: true}}, nil
		default:
			return nil, nil
		}
	})
	if len(left) > 0 || !slices.Equal(sent, []unix.Signal{unix.SIGTERM}) {
		t.Errorf("left %v, sent %v", left, sent)
	}
}
