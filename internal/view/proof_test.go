package view

import (
	"encoding/json"
	"testing"

	"github.com/afrase/deshi/internal/log"
)

func TestProven(t *testing.T) {
	thinks := answer("Yes")
	thinks.Raw = json.RawMessage(`[{"type":"thinking","signature":"s"},{"type":"text","text":"Yes"}]`)
	hidden, silent, refused, elsewhere, item, field, plain := thinks, thinks, thinks, thinks, thinks, thinks, thinks
	field.Raw = json.RawMessage(`{"role":"assistant","content":"Yes","reasoning_content":"Hm"}`)
	plain.Raw = json.RawMessage(`{"role":"assistant","content":"Yes"}`)
	item.Raw = json.RawMessage(`[{"type":"reasoning","encrypted_content":"e"},{"type":"message"}]`)
	hidden.Raw = json.RawMessage(`[{"type":"redacted_thinking","data":"d"},{"type":"text","text":"Yes"}]`)
	silent.Text, refused.Stop, elsewhere.By = "", log.StopRefusal, by(gardener)
	cut := log.Reply{By: by(baker), Cut: true}
	cutText := cut
	cutText.Text = "Ye"
	summary := log.Compact{Request: 7, By: log.CompactByUser, Text: "So far"}

	higher, thinking := baker, baker
	higher.Effort, thinking.Adaptive = "high", true

	effort, all := Proof{Effort: true}, Proof{Effort: true, Thinking: true, Carries: true}
	thought := Proof{Effort: true, Carries: true}
	for name, c := range map[string]struct {
		bodies []log.Body
		want   Proof
	}{
		"nothing yet":                  {[]log.Body{say("Bake"), log.Request{}, log.Void{}, log.Request{}}, Proof{}},
		"a first reply":                {[]log.Body{say("Bake"), thinks}, thought},
		"without thinking":             {[]log.Body{say("Bake"), answer("Yes"), say("Thanks"), answer("Bye")}, effort},
		"hidden thinking":              {[]log.Body{say("Bake"), hidden}, thought},
		"an item of reasoning":         {[]log.Body{say("Bake"), item}, thought},
		"a field of a message":         {[]log.Body{say("Bake"), field}, thought},
		"a message without one":        {[]log.Body{say("Bake"), plain}, effort},
		"a round trip":                 {[]log.Body{say("Bake"), thinks, say("Thanks"), answer("Bye")}, all},
		"a cut one, with text":         {[]log.Body{say("Bake"), thinks, say("Thanks"), cutText}, all},
		"a cut one, without":           {[]log.Body{say("Bake"), thinks, say("Thanks"), cut}, thought},
		"it said nothing":              {[]log.Body{say("Bake"), silent}, effort},
		"it refused":                   {[]log.Body{say("Bake"), refused}, effort},
		"a shrink":                     {[]log.Body{say("Bake"), thinks, say("Thanks"), log.Shrink{}, answer("Bye")}, effort},
		"a shrink of new images":       {[]log.Body{say("Bake"), thinks, say("Thanks"), log.Shrink{New: true}, answer("Bye")}, all},
		"thinking after a shrink":      {[]log.Body{say("Bake"), log.Shrink{}, thinks, say("Thanks"), answer("Bye")}, all},
		"a compaction":                 {[]log.Body{say("Bake"), answer("Yes"), summary}, effort},
		"one with thinking in it":      {[]log.Body{say("Bake"), thinks, summary}, Proof{Effort: true, Thinking: true}},
		"a plain one":                  {[]log.Body{say("Bake"), log.Compact{How: log.CompactPlain}}, Proof{}},
		"picked again":                 {[]log.Body{say("Bake"), thinks, say("Thanks"), thinks, baker}, Proof{Thinking: true, Carries: true}},
		"another effort":               {[]log.Body{say("Bake"), thinks, say("Thanks"), thinks, higher}, Proof{Thinking: true, Carries: true}},
		"asked to think from then on":  {[]log.Body{say("Bake"), thinks, say("Thanks"), thinks, thinking}, Proof{Carries: true}},
		"and then another effort":      {[]log.Body{say("Bake"), thinks, say("Thanks"), thinks, thinking, higher}, Proof{Carries: true}},
		"another model and back":       {[]log.Body{say("Bake"), thinks, say("Thanks"), thinks, gardener, baker}, Proof{Carries: true}},
		"and answered then":            {[]log.Body{say("Bake"), thinks, baker, say("Thanks"), answer("Bye")}, all},
		"another model's":              {[]log.Body{say("Bake"), elsewhere, say("Thanks"), answer("Bye")}, effort},
		"another model":                {[]log.Body{say("Bake"), thinks, say("Thanks"), thinks, gardener}, Proof{}},
		"it was taken back":            {[]log.Body{say("Bake"), thinks, say("Thanks"), answer("Bye"), log.Rewind{To: 4}}, thought},
		"back to before it was picked": {[]log.Body{say("Bake"), thinks, baker, say("Thanks"), answer("Bye"), log.Rewind{To: 4}}, Proof{Carries: true}},
	} {
		if got := Proven(chat(c.bodies...)); got != c.want {
			t.Errorf("%s: got %+v, want %+v", name, got, c.want)
		}
	}
}
