package connect

import (
	"cmp"
	"slices"
)

// Order has the three APIs in the order in which a model is tried of which nobody
// says anything. Most are served over OpenAI's. Chat Completions comes last since a
// chat loses the most there: it has no field for reasoning, and results are only
// text.
var Order = []API{Responses, Messages, Chat}

// rank orders levels. No level is offered or tried just because it stands here.
var rank = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent"}

// LowerEffort gives the highest listed level strictly below the one refused.
// Never guess the order of unfamiliar levels or turn reasoning off with "none".
func LowerEffort(refused string, levels []string) string {
	for i := slices.Index(rank, refused) - 1; i > 0; i-- {
		if slices.Contains(levels, rank[i]) {
			return rank[i]
		}
	}
	return ""
}

// LowestEffort gives the lowest of the levels that a model is known to take. "none" is
// one of them if it is listed. "" says that none has a known place in the order.
func LowestEffort(levels []string) string {
	for _, level := range rank {
		if slices.Contains(levels, level) {
			return level
		}
	}
	return ""
}

// SortEfforts puts levels in their usual order, and at the end those that have none.
func SortEfforts(levels []string) {
	place := func(level string) int {
		if i := slices.Index(rank, level); i >= 0 {
			return i
		}
		return len(rank)
	}
	slices.SortStableFunc(levels, func(a, b string) int { return cmp.Compare(place(a), place(b)) })
}

// Public is what a public list says of a model. It is believed where the user and
// the server say nothing.
type Public struct {
	Prices  *Prices
	API     API // over which it is served by the one who has it; "": not said
	Efforts []string
	Limits  Limits
}

func (l Listing) public(id string) Public {
	if l.Public == nil {
		return Public{}
	}
	return l.Public(id)
}

// APIsFor gives the APIs to ask a model over, the likeliest first, and who says
// so of that one. If the user does, there are no others. What a public list says
// only decides where the server leaves it open, in what it lists and in what it did:
// an API that it took the model over after it had refused another is a sure one.
// Chat Completions is only what the list falls back to, for a maker with an API of
// its own: it doesn't come before another one that the server says it has.
func (l Listing) APIsFor(c Connection, id string) ([]API, Source) {
	if said := cmp.Or(c.Models[id].API, c.API); said != "" {
		return []API{said}, FromUser
	}
	var listed []API
	if i := l.index(id); i >= 0 {
		listed = l.Models[i].APIs
	}
	apis, public, found := slices.Clone(Order), l.public(id).API, l.Found[id]
	if public == Chat && len(listed) > 0 {
		public = ""
	}
	refused := func(a API) bool { return found[a].No }
	moved := slices.ContainsFunc(apis, refused)
	took := func(a API) bool {
		_, known := found[a]
		return moved && known && !refused(a)
	}
	slices.SortStableFunc(apis, func(a, b API) int {
		return cmp.Or(
			first(!refused(a), !refused(b)),
			first(slices.Contains(listed, a), slices.Contains(listed, b)),
			first(took(a), took(b)),
			first(a == public, b == public),
		)
	})
	switch {
	case slices.Contains(listed, apis[0]):
		return apis, FromServer
	case took(apis[0]):
		return apis, FromRefusal
	case apis[0] == public:
		return apis, FromCatalog
	case moved:
		return apis, FromRefusal
	default:
		return apis, FromNobody
	}
}

// first puts what is true before what isn't.
func first(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return -1
	default:
		return 1
	}
}

func (l Listing) index(id string) int {
	return slices.IndexFunc(l.Models, func(m Model) bool { return m.ID == id })
}

// Model gives all that is known of a model, if it is asked over that API. "" is
// the likeliest one.
func (l Listing) Model(c Connection, id string, over API) Model {
	m := Model{ID: id}
	if i := l.index(id); i >= 0 {
		m = l.Models[i]
	}
	apis, from := l.APIsFor(c, id)
	m.API, m.APIFrom = apis[0], from
	if over != "" {
		m.API = over
	}
	said, found, public := c.Models[id], l.Found[id][m.API], l.public(id)
	m.size(c.Limits[id], public.Limits)
	if c.Limits[id].Output == 0 && found.Output > 0 {
		m.Limits.Output = found.Output
	}
	none := []string{}
	if said.NoEffort {
		m.Efforts, m.EffortsFrom = none, FromUser
		return m
	}
	if found.NoEffort && len(said.Efforts) == 0 {
		m.Efforts, m.EffortsFrom = none, FromRefusal
		return m
	}
	m.EffortsFrom = FromServer
	if m.Efforts == nil {
		m.Efforts, m.EffortsFrom = found.Efforts, FromRefusal
	}
	if m.Efforts == nil {
		m.Efforts, m.EffortsFrom = public.Efforts, FromCatalog
	}
	if len(m.Efforts) == 0 && len(said.Efforts) > 0 {
		m.EffortsFrom = FromUser
	}
	all := union(m.Efforts, said.Efforts)
	untaken := func(levels []string) []string {
		return slices.DeleteFunc(slices.Clone(levels), func(e string) bool { return slices.Contains(found.Refused, e) })
	}
	left, others := untaken(all), untaken(l.Usual)
	switch {
	case len(all) == 0 && m.Efforts != nil: // somebody says that there are none
	case len(left) > 0:
		m.Efforts = left
	case len(others) > 0: // if all were refused, the list was wrong
		m.Efforts, m.EffortsFrom = others, FromOthers
	default:
		m.Efforts, m.EffortsFrom = nil, FromNobody
	}
	return m
}

// size fills in what neither the user nor the server says of the size. Some servers
// refuse a request if the chat and the longest reply don't fit together, so a reply
// that only the public list names is no more than a quarter of the window.
func (m *Model) size(typed, public Limits) {
	switch {
	case typed.Window > 0:
		m.LimitsFrom = FromUser
	case m.Limits.Window > 0:
		m.LimitsFrom = FromServer
	case public.Window > 0:
		m.LimitsFrom = FromCatalog
	}
	m.Limits.Window = cmp.Or(m.Limits.Window, public.Window)
	if m.Limits.Output > 0 {
		return
	}
	m.Limits.Output = public.Output
	if m.Limits.Window > 0 {
		m.Limits.Output = min(public.Output, m.Limits.Window/4)
	}
}
