package engine

import (
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/prompts"
)

func TestCompactAgain(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Text("Rye.")}, fake.Reply{fake.Text("Use rye.")},
		fake.Reply{fake.Text("Oat.")}, fake.Reply{fake.Text("Use oat instead.")})
	c := b.create()
	c.asks("Which flour?")
	c.compact("", false)
	c.ends(2)
	c.asks("Not rye.")
	c.compact("Keep the flour", false)
	c.ends(4)
	asked := blocks(t, b.last())
	want := "<compact>\n" + prompts.Compact() + "\n\n" + prompts.CompactUpdate() + "\n\nKeep the flour\n</compact>"
	if last := textOf(t, asked[len(asked)-1]); !strings.Contains(last, want) {
		t.Errorf("the second summary was asked for with %s", last)
	}
}

func TestCompactUpdatesOnlyAVisibleSummary(t *testing.T) {
	model := log.Record{Body: log.Compact{How: log.CompactModel}}
	plain := log.Record{Body: log.Compact{How: log.CompactPlain}}
	rewind := log.Record{Body: log.Rewind{To: 1}}
	for name, records := range map[string][]log.Record{
		"plain replaced model": {model, plain},
		"model was rewound":    {plain, model, rewind},
	} {
		if got := (&summary{}).note(records); got != "<compact>\n"+prompts.Compact()+"\n</compact>" {
			t.Errorf("%s: got %s", name, got)
		}
	}
}
