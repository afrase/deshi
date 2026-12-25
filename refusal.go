package deshi

import (
	"slices"
	"sync"

	"github.com/afrase/deshi/internal/api/messages"
	"github.com/afrase/deshi/internal/log"
)

// refusals are what servers didn't take although nothing in their list said
// so. They are only in memory: the list is seldom asked for again, so what was
// learned from a passing fault would last.
type refusals struct {
	mu    sync.Mutex
	known map[log.By]refusal
}

// refusal is what one model didn't take.
type refusal struct {
	thinking bool
	efforts  []string
}

func (r *refusals) of(model log.By) refusal {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.known[model]
}

// learn takes in that the server took a request with the options now, after it
// had refused the same one with those that were.
func (r *refusals) learn(was, now log.Options) {
	r.mu.Lock()
	defer r.mu.Unlock()
	model := log.By{was.API, was.URL, was.Model}
	no := r.known[model]
	no.thinking = no.thinking || was.Adaptive && !now.Adaptive
	if now.Refused != "" && !slices.Contains(no.efforts, now.Refused) {
		no.efforts = append(slices.Clip(no.efforts), now.Refused) // others may read the old one
	}
	if r.known == nil {
		r.known = map[log.By]refusal{}
	}
	r.known[model] = no
}

// forget is for a server that has just been asked for its list.
func (r *refusals) forget(c Connection) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for model := range r.known {
		if model[0] == string(c.API) && model[1] == c.Address() {
			delete(r.known, model)
		}
	}
}

// fill adds to a model what is known of it beside the server's list.
func (h *Harness) fill(c Connection, m *Model) {
	no := h.refused.of(log.By{string(c.API), c.Address(), m.ID})
	if m.Adaptive == nil && no.thinking {
		m.Adaptive = new(bool)
	}
	m.Listed = m.Efforts != nil
	if !m.Listed && c.API == APIMessages {
		m.Efforts = slices.DeleteFunc(slices.Clone(messages.Efforts), func(effort string) bool {
			return slices.Contains(no.efforts, effort)
		})
	}
}
