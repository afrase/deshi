// Package catalog keeps a copy of a public list of models. It says what many
// servers leave out of their own: efforts, sizes and the API.
package catalog

import (
	"maps"
	"net"
	"net/url"
	"reflect"
	"slices"
	"strings"

	"github.com/afrase/deshi/internal/connect"
)

// List is a copy of the list, ready to be searched. It doesn't change.
type List struct {
	// Usual are the efforts that at least half of the models take which take any.
	Usual []string

	providers map[string]*provider // by id
	alike     map[string]string    // the ids of the providers by their alike form
	// Who makes a model, by the alike form of its id, with and without a maker in
	// front. "" is for several. said is what the list says of it, and named what the
	// ids of other providers have in front.
	said, named map[string]string
}

type provider struct {
	host, path string // of its address; "" for none that says who it is
	models     map[string]entry
	alike      map[string]string // the ids of the models by their alike form
}

// alike is the form in which two ids are the same: some servers write a version
// with dots and some with dashes.
func alike(id string) string { return strings.ReplaceAll(strings.ToLower(id), ".", "-") }

// note keeps one value for a key, or "" if there are several.
func note(all map[string]string, key, value string) {
	if old, ok := all[key]; ok && old != value {
		value = ""
	}
	all[key] = value
}

func newList(providers map[string]savedProvider) *List {
	l := &List{
		Usual: usual(providers), providers: map[string]*provider{},
		alike: map[string]string{}, said: map[string]string{}, named: map[string]string{},
	}
	for id, saved := range providers {
		p := &provider{models: saved.Models, alike: map[string]string{}}
		// On this computer anything may be behind an address.
		if u, err := url.Parse(saved.URL); err == nil && !loopback(u) {
			p.host, p.path = host(u), u.Path
		}
		for model := range saved.Models {
			note(p.alike, alike(model), model)
		}
		l.providers[id] = p
		note(l.alike, alike(id), id)
	}
	for _, p := range providers {
		for id, e := range p.Models {
			maker, model := split(id)
			if e.Maker != "" && !e.Renamed {
				note(l.said, alike(model), e.Maker)
				if maker != "" {
					note(l.said, alike(maker+"/"+model), e.Maker)
				}
			}
			// A name that somebody gives only with his own in front is as good as any
			// alias, as "auto". So the maker has to have it alone too.
			if p := l.provider(maker); p != nil {
				if e, ok := p.of(model); ok && (e.Maker == "" || alike(e.Maker) == alike(maker)) { // else it only serves it
					note(l.named, alike(model), alike(maker))
				}
			}
		}
	}
	return l
}

// split gives the last two parts of an id. Gateways may put more in front.
func split(id string) (maker, model string) {
	parts := strings.Split(id, "/")
	if n := len(parts); n > 1 {
		maker = parts[n-2]
	}
	return maker, parts[len(parts)-1]
}

// usual gives the efforts that most models take, in their usual order.
func usual(providers map[string]savedProvider) []string {
	count, all := map[string]int{}, 0
	for _, p := range providers {
		for _, e := range p.Models {
			if len(e.Efforts) > 0 {
				all++
			}
			for _, effort := range e.Efforts {
				count[effort]++
			}
		}
	}
	maps.DeleteFunc(count, func(_ string, n int) bool { return 2*n < all })
	efforts := slices.Sorted(maps.Keys(count))
	connect.SortEfforts(efforts)
	return efforts
}

// At gives what the list says of the models of a server, by their ids there. What it
// doesn't have, or has several of, is empty.
//
// Providers differ in what they say of one model. So the right one is the provider
// at that address, and else the one that makes the model: it stands in front of
// the id, or the list itself says who it is. Nothing is made out from a mere
// likeness of names.
func (l *List) At(address string) func(id string) connect.Public {
	here := l.serving(address)
	return func(id string) connect.Public {
		for _, group := range here {
			if e, ok := same(group, id); ok {
				return e.public()
			}
		}
		maker, model := split(id)
		if e, ok := l.of(maker, model); ok {
			return e.public()
		}
		key := alike(model)
		if maker != "" {
			key = alike(maker + "/" + model)
		}
		maker, ok := l.said[key]
		if !ok {
			maker = l.named[key]
		}
		e, _ := l.of(maker, model)
		return e.public()
	}
}

// Latest gives the prices of the model that an alias as "mill/rye-latest" stands
// for: the newest that its maker calls "rye" and a version. The maker has to stand in
// front. nil is for any other id. Which model answers only the server knows, so
// nothing else is taken from here.
func (l *List) Latest(id string) *connect.Prices {
	maker, model := split(id)
	family, ok := strings.CutSuffix(alike(model), "latest")
	p := l.provider(maker)
	if !ok || p == nil || len(family) < 2 || !strings.HasSuffix(family, "-") {
		return nil
	}
	var newest entry
	for id, e := range p.models {
		_, name := split(id)
		version, ok := strings.CutPrefix(alike(name), family)
		if !ok || version == "" || strings.Trim(version, "0123456789-") != "" || e.Since == "" || e.Since < newest.Since {
			continue
		}
		if e.Since == newest.Since && !reflect.DeepEqual(e.Prices, newest.Prices) {
			e.Prices = nil // nobody knows which of the two it is
		}
		newest = e
	}
	return newest.Prices
}

// of gives a provider's entry for a model. Some have their own name in front of the
// ids of what they make.
func (l *List) of(maker, model string) (entry, bool) {
	p := l.provider(maker)
	if p == nil {
		return entry{}, false
	}
	if e, ok := p.of(model); ok {
		return e, true
	}
	return p.of(maker + "/" + model)
}

func (l *List) provider(id string) *provider {
	if p := l.providers[id]; p != nil {
		return p
	}
	return l.providers[l.alike[alike(id)]]
}

func (p *provider) of(model string) (entry, bool) {
	e, ok := p.models[model]
	if !ok {
		e, ok = p.models[p.alike[alike(model)]]
	}
	return e, ok
}

// serving gives the providers on the host of an address, those first whose path is
// the most like it: a host may have several plans.
func (l *List) serving(address string) [][]*provider {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" {
		return nil
	}
	by := map[int][]*provider{}
	for _, p := range l.providers {
		if p.host == host(u) {
			n := common(p.path, u.Path)
			by[n] = append(by[n], p)
		}
	}
	var all [][]*provider
	for _, n := range slices.Backward(slices.Sorted(maps.Keys(by))) {
		all = append(all, by[n])
	}
	return all
}

// common counts the parts that two paths have in common at their beginning.
func common(a, b string) int {
	as, bs := strings.Split(strings.Trim(a, "/"), "/"), strings.Split(strings.Trim(b, "/"), "/")
	n := 0
	for n < min(len(as), len(bs)) && as[n] == bs[n] {
		n++
	}
	return n
}

// same gives the entry that all of the providers have which know the model.
func same(group []*provider, id string) (found entry, ok bool) {
	for _, p := range group {
		e, has := p.of(id)
		switch {
		case !has:
		case ok && !reflect.DeepEqual(e, found):
			return entry{}, false
		default:
			found, ok = e, true
		}
	}
	return found, ok
}

func host(u *url.URL) string {
	return strings.TrimSuffix(strings.ToLower(u.Host), map[string]string{"https": ":443", "http": ":80"}[u.Scheme])
}

func loopback(u *url.URL) bool {
	name := u.Hostname()
	return strings.EqualFold(name, "localhost") || net.ParseIP(name).IsLoopback()
}
