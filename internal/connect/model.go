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

// rank sorts levels that somebody has named in no order. No level is ever offered
// because it stands here.
var rank = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}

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

// APIsFor gives the APIs to ask a model over, the likeliest first, and who says
// so of that one. If the user does, there are no others.
func (l Listing) APIsFor(c Connection, id string) ([]API, Source) {
	if said := cmp.Or(c.Models[id].API, c.API); said != "" {
		return []API{said}, FromUser
	}
	var listed []API
	if i := l.index(id); i >= 0 {
		listed = l.Models[i].APIs
	}
	apis := slices.Clone(Order)
	refused := func(a API) bool { return l.Found[id][a].No }
	slices.SortStableFunc(apis, func(a, b API) int {
		return cmp.Or(
			first(!refused(a), !refused(b)),
			first(slices.Contains(listed, a), slices.Contains(listed, b)),
		)
	})
	switch {
	case slices.Contains(listed, apis[0]):
		return apis, FromServer
	case slices.ContainsFunc(apis, refused):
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
	said, found := c.Models[id], l.Found[id][m.API]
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
	if len(m.Efforts) == 0 && len(said.Efforts) > 0 {
		m.EffortsFrom = FromUser
	}
	all := union(m.Efforts, said.Efforts)
	left := slices.DeleteFunc(slices.Clone(all), func(e string) bool { return slices.Contains(found.Refused, e) })
	switch {
	case len(all) == 0 && m.Efforts != nil: // the server says that there are none
	case len(left) == 0: // if all were refused, the list was wrong
		m.Efforts, m.EffortsFrom = nil, FromNobody
	default:
		m.Efforts = left
	}
	return m
}
