package engine

import (
	"regexp"
	"strings"

	"github.com/afrase/deshi/fake"
)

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
