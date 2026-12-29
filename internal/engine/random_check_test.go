package engine

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// check looks at the path and at what a screen would show.
func (p *player) check() {
	p.t.Helper()
	if got := view.Path(p.records); !reflect.DeepEqual(got, p.path) {
		p.t.Fatalf("the path is\n%+v\nwant\n%+v", got, p.path)
	}
	p.checkSkills()
	started, shown := map[string]int{}, map[int64]bool{}
	var options OptionsChanged
	for _, e := range history(p.records) {
		if shown[e.N] {
			p.t.Fatalf("event %d is shown twice", e.N)
		}
		shown[e.N] = true
		switch b := e.Body.(type) {
		case OptionsChanged:
			options = b
		case CommandStarted:
			started[b.Call]++
		case CommandEnded:
			if started[b.Call] == 0 {
				p.t.Fatalf("%s ended without a start", b.Call)
			}
		default:
		}
	}
	if options.Model != p.options.Model {
		p.t.Fatalf("the history says %q is picked, not %q", options.Model, p.options.Model)
	}
	for _, c := range p.running {
		if started[c] != 1 {
			p.t.Fatalf("%s runs and is shown %d times", c, started[c])
		}
	}
	for _, r := range p.path {
		if e, ok := r.Body.(log.Ended); !shown[r.N] && (!ok || started[e.Call] > 0) {
			p.t.Fatalf("record %d counts and isn't shown", r.N)
		}
	}
}

// reopen reads the chat back.
func (p *player) reopen() {
	p.t.Helper()
	if err := p.log.Close(); err != nil {
		p.t.Fatal(err)
	}
	l, records, err := log.Open(p.log.Dir())
	if err != nil {
		p.t.Fatal(err)
	}
	if l.ReadOnly() != nil || !reflect.DeepEqual(records, p.records) {
		p.t.Fatalf("read back, the chat differs (%v)\ngot  %+v\nwant %+v", l.ReadOnly(), records, p.records)
	}
	if got := eventsOf(records); !reflect.DeepEqual(got, p.live) {
		p.t.Fatalf("replayed\n%+v\nlive\n%+v", got, p.live)
	}
	p.log = l
}

// cut opens the chat as crashes at many places would leave it.
func (p *player) cut() {
	const name = "log.jsonl"
	data, err := os.ReadFile(filepath.Join(p.log.Dir(), name))
	if err != nil {
		p.t.Fatal(err)
	}
	dir := p.t.TempDir()
	for range 50 {
		size := p.rng.IntN(len(data) + 1)
		if err := os.WriteFile(filepath.Join(dir, name), data[:size], 0o600); err != nil {
			p.t.Fatal(err)
		}
		l, records, err := log.Open(dir)
		if err != nil {
			p.t.Fatalf("cut at %d: %v", size, err)
		}
		if n := bytes.Count(data[:size], []byte("\n")); len(records) != n || n > 0 && !reflect.DeepEqual(records, p.records[:n]) {
			p.t.Fatalf("cut at %d: got %+v", size, records)
		}
		if err := errors.Join(l.Repair(), l.Close()); err != nil {
			p.t.Fatalf("cut at %d: %v", size, err)
		}
	}
}
