package engine

import (
	"slices"
	"sync"

	"github.com/afrase/deshi/internal/attempt"
	"github.com/afrase/deshi/internal/connect"
	"github.com/afrase/deshi/internal/log"
)

// refusals are what servers didn't take although they never said so. They are
// guesses and only in memory: what was learned from a passing fault would last
// otherwise. What a server names is kept in the list of its models, and so is a field
// of which it is as good as named (attempt.State.Culprit).
type refusals struct {
	mu    sync.Mutex
	known map[log.By]refusal
}

// refusal is what one model didn't take.
type refusal struct {
	thinking bool
	found    connect.Found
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
	found := connect.Found{Without: now.Without}
	if now.Refused != "" {
		found.Refused = []string{now.Refused}
	}
	no.found = no.found.Add(found)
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
		if model[1] == c.Address() {
			delete(r.known, model)
		}
	}
}

// Listing gives all that is known of a server.
func (h *Harness) Listing(c Connection) (connect.Listing, error) {
	l, err := h.connections.Listing(c)
	if err != nil {
		return l, err
	}
	if list := h.publicList(); list != nil {
		l.Public, l.Usual = list.At(c.Address()), list.Usual
	}
	h.refused.mu.Lock()
	defer h.refused.mu.Unlock()
	for by, no := range h.refused.known {
		if by[1] != c.Address() {
			continue
		}
		if l.Found == nil {
			l.Found = map[string]map[API]connect.Found{}
		}
		if l.Found[by[2]] == nil {
			l.Found[by[2]] = map[API]connect.Found{}
		}
		l.Found[by[2]][API(by[0])] = l.Found[by[2]][API(by[0])].Add(no.found)
	}
	return l, nil
}

// known gives a model with all that is known of it, asked over that API, or for
// "" over the likeliest.
func (h *Harness) known(c Connection, l connect.Listing, id string, over API) Model {
	m := l.Model(c, id, over)
	if m.Adaptive == nil && h.refused.of(log.By{string(APIMessages), c.Address(), id}).thinking {
		m.Adaptive = new(bool)
	}
	return m
}

// learn keeps what came out when a server took a request at last.
func (h *Harness) learn(c Connection, a attempt.State) {
	h.refused.learn(a.Start, a.Shown())
	f := a.Found
	if a.Culprit != "" {
		f.Without = append(slices.Clip(f.Without), a.Culprit)
	}
	if f.NoEffort || f.Refused != nil || f.Without != nil || f.Asked > 0 {
		h.keep(c, a.Start.Model, API(a.Start.API), f)
	}
}

// keepMove keeps over which API a server took a model at last.
func (h *Harness) keepMove(c Connection, a attempt.State) {
	if err := h.connections.Moved(c, a.Options.Model, a.RefusedBy, API(a.Options.API)); err != nil {
		h.config.Log.Warn("the API of a model could not be kept", "connection", c.Name, "error", err)
	}
}

func (h *Harness) keep(c Connection, model string, over API, f connect.Found) {
	if err := h.connections.Learn(c, model, over, f); err != nil {
		h.config.Log.Warn("what a server said of a model could not be kept", "connection", c.Name, "error", err)
	}
}
