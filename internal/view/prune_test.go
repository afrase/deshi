package view

import (
	"slices"
	"strings"
	"testing"

	"github.com/afrase/deshi/internal/log"
)

func TestPrunable(t *testing.T) {
	bodies := slices.Concat([]log.Body{say("Bake")}, ran("c1", 9000), ran("c2", 10), ran("c3", 6000))
	if got := Prunable(chat(bodies...)); len(got) != 1 || got[0].Call != "c1" {
		t.Fatalf("only c1 is large enough and seen already: %v", got)
	}
	bodies = append(bodies, answer("Baked"))
	first := Prunable(chat(bodies...))[0]
	bodies = append(bodies, log.Shrink{Drop: first.Drop})
	if got := Prunable(chat(bodies...)); len(got) != 1 || got[0].Call != "c3" {
		t.Errorf("c1 is gone: %v", got)
	}
	if got := Prunable(chat(append(bodies, log.Compact{Text: "Short"})...)); len(got) != 0 {
		t.Errorf("after compaction: %v", got)
	}
	if got := Prunable(chat(append(bodies, log.Rewind{To: 6}, answer("Again"))...)); len(got) != 1 || got[0].Call != "c1" {
		t.Errorf("after rewind: %v", got)
	}
}

func TestPrunableProtectsInputsAndQuestions(t *testing.T) {
	for _, r := range []log.Result{{How: log.HowRunning}, {How: log.HowEnded, Left: true}, {How: log.HowEnded, Asks: true}, {How: log.HowStopped}, {How: log.HowEnded}} {
		r.Call, r.Text, r.Images = "c1", strings.Repeat("x", 5000)+"\n[done]", []log.Image{image("tool", 5000)}
		got := Prunable(chat(log.Input{Images: []log.Image{image("user", 9000)}}, ask("Go", "c1", "one"), log.Command{Call: "c1", Out: "out/c1.txt"}, r, answer("Yes")))
		if r.How == log.HowEnded && !r.Asks && !r.Left {
			if len(got) != 1 || got[0].Images != 1 || len(got[0].Drop) != 2 || !strings.Contains(got[0].Drop[1].Text, "tool.png") {
				t.Errorf("missing the tool image: %v", got)
			}
		} else if len(got) > 0 {
			t.Errorf("unexpected candidate: %v", got)
		}
	}
}
