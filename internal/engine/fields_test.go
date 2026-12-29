package engine

import (
	"slices"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
)

// sentFields gives for each request which of these fields it had.
func (b *bakery) sentFields(names ...string) string {
	var all []string
	for _, r := range b.posts() {
		var sent strings.Builder
		for _, name := range names {
			if strings.Contains(string(r.Body), `"`+name+`":`) {
				sent.WriteString(name[:1])
			}
		}
		all = append(all, sent.String())
	}
	return strings.Join(all, " ")
}

// A server may refuse a field and name only what is inside it. Ours go one by one then,
// so that the others stay. What it said of a field is worth keeping for the next program
// too. A word that may mean anything is not, nor is a fault that has passed.
func TestAFieldThatNobodyNames(t *testing.T) {
	yes := fake.Reply{fake.Text("Yes.")}
	for name, c := range map[string]struct {
		lacks, says string
		first, then string // the fields of the first message's requests, and of another program's
	}{
		"inside it":      {"cache_control", "Failed to deserialize the JSON body: unknown field `type`, expected `ttl` at line 1", "csp sp", "sp"},
		"a later one":    {"prompt_cache_key", "Extra inputs are not permitted", "csp sp p ", "cs"},
		"no field":       {"cache_control", "what?", "csp sp", "csp sp"},
		"unknown error":  {"cache_control", "an unknown error occurred", "csp sp", "csp sp"},
		"named outright": {"store", "Unrecognized request argument supplied: 'store'", "csp cp", "cp"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, yes, yes, yes)
			b.over(APIChat)
			b.silent(fake.Model{Lacks: []string{c.lacks}, Refuses: fake.HTTPError{Status: 400, Body: `{"error":{"message":"` + c.says + `"}}`}})
			fields := []string{"cache_control", "store", "prompt_cache_key"}
			chat := b.createSilent("")
			chat.asks("Bake")
			if got := b.sentFields(fields...); got != c.first {
				t.Errorf("the requests had %q", got)
			}
			chat.asks("Again") // this chat knows it
			sent := len(b.posts())
			chat.closeAndCompare()
			next := b.again()
			next.createSilent("").asks("Slice")
			if got := strings.Join(strings.Split(b.sentFields(fields...), " ")[sent:], " "); got != c.then {
				t.Errorf("after a restart the requests had %q", got)
			}
		})
	}
}

// A server that fails has no word for the reason, and each try takes long. So all of the
// fields go at once then.
func TestFieldsOfAServerThatFails(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Text("Yes.")})
	b.over(APIChat)
	b.silent(fake.Model{Lacks: []string{"stream_options"}, Refuses: fake.HTTPError{Status: 500, Body: "what?"}})
	b.createSilent("").asks("Bake")
	sent := strings.Split(b.sentFields("cache_control", "store", "prompt_cache_key"), " ")
	if n := len(sent); sent[n-1] != "" || slices.ContainsFunc(sent[:n-1], func(s string) bool { return s != "csp" }) {
		t.Errorf("the requests had %q", sent)
	}
}

// A price for reading from the cache and none for writing to it shows that a model
// caches unasked. The field stays if anybody has a price for writing, or if nobody
// says anything: a chat that isn't cached costs far more than a refusal.
func TestWhoIsAskedToCache(t *testing.T) {
	const (
		reads  = `"input":2,"output":4,"cache_read":0.2`
		writes = reads + `,"cache_write":2.5`
	)
	for name, c := range map[string]struct {
		over         API
		here, maker  string // the prices of the provider at this address, and of the maker
		mine, listed *Prices
		unasked      bool
	}{
		"nobody knows":                   {over: APIChat},
		"no word of a cache":             {over: APIChat, here: `"input":2,"output":4`},
		"it only reads":                  {over: APIChat, here: reads, unasked: true},
		"it only reads, Responses":       {over: APIResponses, here: reads, unasked: true},
		"the Messages API has the field": {over: APIMessages, here: reads},
		"writing is free":                {over: APIChat, here: reads + `,"cache_write":0`, unasked: true},
		"it writes":                      {over: APIChat, here: writes},
		"the list here has forgotten it": {over: APIChat, here: reads, maker: writes},
		"the user says it writes":        {over: APIChat, here: reads, mine: &Prices{CacheWrite: new(1.0)}},
		"the user says it reads":         {over: APIChat, mine: &Prices{CacheRead: new(0.0)}, unasked: true},
		"the server says it writes":      {over: APIChat, here: reads, listed: &Prices{CacheWrite: new(1.0)}},
		"the server says it reads":       {over: APIChat, listed: &Prices{CacheRead: new(1.0)}, unasked: true},
	} {
		t.Run(name, func(t *testing.T) {
			list := newLibrary(t)
			list.text = `{"shop": {"api": "https://shop.test/v1", "models": {"mill/loaf": {"cost": {` + c.here + `}}}},
				"mill": {"models": {"loaf": {"cost": {` + c.maker + `}}}}}`
			b := newBakery(t, list.use)
			b.must(b.RefreshCatalog(t.Context()))
			conn := Connection{Name: "shop", BaseURL: "https://shop.test/v1", Models: map[string]Said{"mill/loaf": {Prices: c.mine}}}
			l, err := b.Listing(conn)
			b.must(err)
			l.Models = []Model{{ID: "mill/loaf", Prices: c.listed}}
			if got := b.OptionsFor(conn, l, Options{Connection: "shop", Model: "mill/loaf"}, c.over).AutoCache; got != c.unasked {
				t.Errorf("it caches unasked: %v", got)
			}
		})
	}
}

// Such a model gets no field that it may refuse, and keeps the others.
func TestAModelThatCachesUnasked(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Text("Yes.")}, fake.Reply{fake.Text("Yes.")})
	b.over(APIChat)
	b.edit(func(c *Connection) { c.Models = map[string]Said{"loaf": {Prices: &Prices{CacheRead: new(0.1)}}} })
	b.silent(fake.Model{Lacks: []string{"cache_control"}})
	chat := b.createSilent("")
	chat.asks("Bake")
	chat.asks("Again")
	if got := b.sentFields("cache_control", "store", "prompt_cache_key"); got != strings.Repeat(" sp", 2)[1:] {
		t.Errorf("the requests had %q", got)
	}
	chat.closeAndCompare()
}
