package deshi

import (
	"regexp"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// What is left out after each failure, one after the other. T is the thinking,
// E the effort, F that the model's own thinking is left out too.
func TestLess(t *testing.T) {
	unsure := log.Options{Model: "bakery/Loaf-Thinking", Adaptive: true, Unsure: true, Effort: "high"}
	listed := unsure
	listed.Unsure, listed.Efforts = false, []string{"low"}
	onlyEffort := unsure
	onlyEffort.Adaptive, onlyEffort.Unsure = false, false
	noEffort := unsure
	noEffort.Effort = ""
	for name, c := range map[string]struct {
		options log.Options
		proof   view.Proof
		words   []string
		want    string // what is still sent after each, and no where nothing could be left out
	}{
		"thinking is named":        {unsure, view.Proof{}, []string{"thinking: Extra inputs", "no"}, "E, -"},
		"adaptive is named":        {unsure, view.Proof{}, []string{"Adaptive is unknown"}, "E"},
		"the effort is named":      {unsure, view.Proof{}, []string{"the EFFORT high is unknown"}, "T"},
		"its field is named":       {unsure, view.Proof{}, []string{"output_config: unknown"}, "T"},
		"both are":                 {unsure, view.Proof{}, []string{"thinking and effort", "thinking and effort", "what?"}, "E, -, - no"},
		"neither is":               {unsure, view.Proof{}, []string{"what?", "what?", "what?", "what?"}, "E, -, TE no, TE no"},
		"a thinking level":         {unsure, view.Proof{}, []string{"Thinking level HIGH is unknown", "no"}, "T, -"},
		"its field, with thinking": {unsure, view.Proof{}, []string{"thinking_config.thinking_level", "thinkingLevel", "what?"}, "E, -, - no"},
		"a level, and no effort":   {noEffort, view.Proof{}, []string{"no thinking level", "what?"}, "-, - no"},
		"the model's name":         {unsure, view.Proof{}, []string{"bakery/loaf-thinking: no effort", "loaf-thinking says no"}, "T, -"},
		"named after a guess":      {unsure, view.Proof{}, []string{"what?", "effort", "what?", "what?"}, "E, -, T no, T no"},
		"named after a wrong one":  {unsure, view.Proof{}, []string{"what?", "what?", "what?", "effort", "what?", "thinking"}, "E, -, TE no, T, T no, -"},
		"a guess after a name":     {unsure, view.Proof{}, []string{"thinking", "what?", "what?"}, "E, -, E no"},
		"all is listed":            {listed, view.Proof{}, []string{"thinking", "effort", "what?"}, "TE no, TE, TE no"},
		"unknown effort field":     {listed, view.Proof{}, []string{"unknown parameter: reasoning.effort"}, "T"},
		"all is proven":            {unsure, view.Proof{Effort: true, Thinking: true, Carries: true}, []string{"thinking", "effort"}, "TE no, TE no"},
		"the effort is proven":     {unsure, view.Proof{Effort: true}, []string{"effort", "what?"}, "E, TE no"},
		"it carries thinking":      {unsure, view.Proof{Effort: true, Carries: true}, []string{"signature in thinking", "what?"}, "EF, EF no"},
		"it does, and a guess":     {unsure, view.Proof{Effort: true, Carries: true}, []string{"what?", "what?"}, "EF, TE no"},
		"named, then a guess":      {unsure, view.Proof{Carries: true}, []string{"thinking", "what?", "what?"}, "EF, F, EF no"},
		"an effort alone":          {onlyEffort, view.Proof{}, []string{"thinking", "what?"}, "-, E no"},
		"it only carries thinking": {onlyEffort, view.Proof{Carries: true}, []string{"thinking", "what?", "what?"}, "EF, F, EF no"},
		"it does, and two guesses": {onlyEffort, view.Proof{Carries: true}, []string{"what?", "what?", "what?"}, "EF, F, EF no"},
		"it does, and an effort":   {onlyEffort, view.Proof{Carries: true}, []string{"effort", "thinking", "what?"}, "-, F, F no"},
		"it carries what is taken": {onlyEffort, view.Proof{Effort: true, Thinking: true, Carries: true}, []string{"thinking"}, "E no"},
		"thinking alone":           {noEffort, view.Proof{}, []string{"effort", "what?"}, "-, T no"},
		"a model without either":   {log.Options{Model: "bun"}, view.Proof{}, []string{"thinking"}, "- no"},
		"an effort that is listed": {log.Options{Model: "bun", Effort: "high", Efforts: []string{}}, view.Proof{}, []string{"what?", "effort"}, "E no, -"},
	} {
		a := newAttempt(c.options)
		var got []string
		for _, words := range c.words {
			ok := a.less(c.proof, &log.Error{Status: 400, Kind: string(KindRefused), Message: words}, 7)
			sent := ""
			if a.options.Adaptive {
				sent += "T"
			}
			if a.options.Effort != "" {
				sent += "E"
			}
			if a.forget != nil {
				sent += "F"
				if a.forget.Why != "400" || a.forget.Before != 7 {
					t.Errorf("%s: %+v", name, a.forget)
				}
			}
			if sent == "" {
				sent = "-"
			}
			if !ok {
				sent += " no"
			}
			got = append(got, sent)
			if a.options.Refused != "" != (c.options.Effort != a.options.Effort) || a.options.Unsure && !a.options.Adaptive {
				t.Errorf("%s: after %q the options are %+v", name, words, a.options)
			}
		}
		if got := strings.Join(got, ", "); got != c.want {
			t.Errorf("%s: got %s, want %s", name, got, c.want)
		}
	}
}

// silent sets what the model "loaf" takes, of which the list has the name
// alone.
func (b *bakery) silent(m fake.Model) {
	b.t.Helper()
	m.ID, m.Silent = "loaf", true
	b.server.SetModels(m, fake.Model{ID: "baker-1", Adaptive: true, Efforts: []string{"low", "high"}})
	_, err := b.Refresh(b.t.Context(), "work")
	b.must(err)
}

func (b *bakery) createSilent(effort string) *chat {
	b.t.Helper()
	s, err := b.Create(b.t.Context(), b.folder, Options{Connection: "work", Model: "loaf", Effort: effort})
	b.must(err)
	return b.watch(s)
}

var sentEffort = regexp.MustCompile(`"(?:output_config":\{"effort|reasoning":\{"effort|reasoning_effort)":"(\w+)"`)

// efforts gives the effort that each request had, - for none.
func (b *bakery) efforts() string {
	var all []string
	for _, r := range b.posts() {
		sent := "-"
		if m := sentEffort.FindSubmatch(r.Body); m != nil {
			sent = string(m[1])
		}
		all = append(all, sent)
	}
	return strings.Join(all, "|")
}

// refusedEfforts gives the efforts that the events say were refused.
func refusedEfforts(events []Event) string {
	var all []string
	for _, e := range events {
		if o, ok := e.Body.(OptionsChanged); ok && o.Refused != "" {
			all = append(all, o.Refused)
		}
	}
	return strings.Join(all, " ")
}
