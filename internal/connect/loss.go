package connect

import "slices"

// Gaps records signs of an incomplete reply. Missing details alone are
// normal because some servers list only model IDs.
type Gaps struct {
	Cut bool // a page is missing or an entry has no usable ID
	Of  map[string]Gap
}

// Gap records problems and extra details for one model.
type Gap struct {
	Odd   bool // a field can't be read
	Short bool // a list of effort levels or APIs has entries that can't be read
	Vague bool // a request for details failed or omitted this model
	Added bool // a separate request supplied details for this model
}

// Or combines flags from two replies about the same model.
func (g Gap) Or(more Gap) Gap {
	return Gap{g.Odd || more.Odd, g.Short || more.Short, g.Vague || more.Vague, g.Added || more.Added}
}

// LossError identifies what an incomplete reply would erase.
type LossError string

// The losses.
const (
	ErrLostAll     LossError = "no model is left"
	ErrLostModels  LossError = "models are missing"
	ErrLostDetails LossError = "details are missing"
)

func (l LossError) Error() string { return string(l) }

// loss accepts removals from a complete list. An empty list is the exception:
// the server may have failed to list any models.
func (g Gaps) loss(before, now []savedModel) error {
	if len(before) > 0 && len(now) == 0 {
		return ErrLostAll
	}
	listed := make(map[string]savedModel, len(now))
	for _, m := range now {
		listed[m.ID] = m
	}
	for _, was := range before {
		m, there := listed[was.ID]
		gap := g.Of[was.ID]
		if gap.Short && was.Details == "" {
			was = was.withoutGuesses()
		}
		switch {
		case !there && (g.Cut || gap.Odd):
			return ErrLostModels
		case there && (gap.Odd || gap.Vague && was.Details != inList) && was.saysMore(m),
			there && gap.Short && (lacks(m.Efforts, was.Efforts) || lacks(m.APIs, was.APIs)):
			return ErrLostDetails
		}
	}
	return nil
}

// withoutGuesses ignores empty strings and empty effort lists from older
// versions. They may reflect unreadable entries that would otherwise block
// every refresh from the same server.
func (m savedModel) withoutGuesses() savedModel {
	m.Efforts = slices.DeleteFunc(slices.Clone(m.Efforts), func(e string) bool { return e == "" })
	if len(m.Efforts) == 0 {
		m.Efforts = nil
	}
	return m
}

// lacks reports whether the new list omits any previous value.
func lacks[T comparable](list, them []T) bool {
	return slices.ContainsFunc(them, func(one T) bool { return !slices.Contains(list, one) })
}

// saysMore reports whether a known detail is now unknown. An empty list
// of effort levels means the model takes no effort setting.
func (m savedModel) saysMore(now savedModel) bool {
	named := func(m savedModel) bool { return m.Name != "" && m.Name != m.ID }
	return m.Window > 0 && now.Window == 0 || m.Output > 0 && now.Output == 0 ||
		m.APIs != nil && now.APIs == nil || m.Adaptive != nil && now.Adaptive == nil ||
		m.Efforts != nil && now.Efforts == nil || m.Prices != nil && now.Prices == nil ||
		named(m) && !named(now)
}
