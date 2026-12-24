package deshi

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/afrase/deshi/internal/log"
)

func TestDue(t *testing.T) {
	first := []log.Body{
		log.Session{}, log.Input{Text: "Serve"},
		log.Command{Call: "c1", Command: "make\n  serve", PID: 42, Out: "out/c1.txt"}, log.Result{Call: "c1", How: log.HowRunning},
	}
	end := log.Ended{Call: "c1", How: log.HowEnded, Exit: new(1), Took: (2*time.Hour + time.Minute).Milliseconds()}
	note := func(how string) []string {
		return []string{`<note kind="command ended" call="c1">make serve, process 42: ` + how + ` Output: "$DESHI_CHAT/out/c1.txt"</note>`}
	}
	told := log.Input{Told: &log.Told{Ended: []string{"c1"}}}
	for name, c := range map[string]struct {
		more  []log.Body
		notes []string
		wakes bool
	}{
		"nothing has ended":    {nil, nil, false},
		"it has ended":         {[]log.Body{end}, note("exit 1 after 2 h 1 min."), true},
		"the user stopped it":  {[]log.Body{log.Ended{Call: "c1", How: log.HowStopped, Took: 3000}}, note("stopped by the user after 3 s."), false},
		"a limit stopped it":   {[]log.Body{log.Ended{Call: "c1", How: log.HowStopped, Reason: "the disk is full"}}, note("stopped after 0 s: the disk is full."), true},
		"a crash cut it off":   {[]log.Body{log.Ended{Call: "c1", How: log.HowUnknown}}, note("cut off when the program that ran it ended."), true},
		"it was told":          {[]log.Body{end, told}, nil, false},
		"it was told and cut":  {[]log.Body{end, told, log.Rewind{To: 5}}, note("exit 1 after 2 h 1 min."), true},
		"its start was cut":    {[]log.Body{end, log.Rewind{To: 2}}, nil, false},
		"a summary told it":    {[]log.Body{end, log.Compact{Told: told.Told}}, nil, false},
		"a summary said it is": {[]log.Body{log.Compact{Told: &log.Told{Running: []string{"c1"}}}, end}, note("exit 1 after 2 h 1 min."), true},
	} {
		var records []log.Record
		for _, b := range slices.Concat(first, c.more) {
			records = append(records, log.Record{N: int64(len(records) + 1), Body: b})
		}
		if n := due(records); !reflect.DeepEqual(n.notes, c.notes) || n.wakes != c.wakes || (n.told == nil) != (c.notes == nil) {
			t.Errorf("%s: got %q, %v", name, n.notes, n.wakes)
		}
	}
}
