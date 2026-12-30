package engine

import (
	"fmt"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
)

// ttls gives for how long each request asked the server to cache it: - for the server's
// default, and nothing for one without the mark.
func (b *bakery) ttls() string {
	var all []string
	for _, r := range b.posts() {
		_, mark, marked := strings.Cut(string(r.Body), `"cache_control":{"type":"ephemeral"`)
		switch {
		case !marked:
			all = append(all, "")
		case strings.HasPrefix(mark, `,"ttl":"1h"}`):
			all = append(all, "1h")
		default:
			all = append(all, "-")
		}
	}
	return strings.Join(all, "|")
}

var charges = &Prices{Input: new(4.0), Output: new(20.0), CacheRead: new(0.2), CacheWrite: new(5.0)}

// Messages can ask for an hour automatically. The other APIs need an
// explicit duration on the connection, not just a program default.
func TestForHowLongAChatIsCached(t *testing.T) {
	reads := &Prices{CacheRead: new(0.2)}
	for name, c := range map[string]struct {
		program, user Cache
		prices        *Prices
		over          string // the three APIs: Messages, Responses, Chat Completions
	}{
		"by itself":                   {"", "", charges, "1h||"},
		"nobody has a price":          {"", "", nil, "-||"},
		"short program, no price":     {CacheMinutes, "", nil, "-||"},
		"user opts in, no price":      {"", CacheMinutes, nil, "-|-|-"},
		"it caches unasked":           {"", "", reads, "-||"},
		"the program is over soon":    {CacheMinutes, "", charges, "-||"},
		"program default is one hour": {CacheHour, "", charges, "1h||"},
		"the user wants less":         {"", CacheMinutes, charges, "-|-|-"},
		"the user wants it":           {CacheMinutes, CacheHour, charges, "1h|1h|1h"},
		"the user wants it, no price": {"", CacheHour, nil, "1h|1h|1h"},
		"wanted, but it does unasked": {"", CacheHour, reads, "1h||"},
	} {
		t.Run(name, func(t *testing.T) {
			yes := fake.Reply{fake.Text("Yes.")}
			b := newBakery(t, func(config *Config) { config.Cache = c.program }, yes, yes, yes)
			b.silent(fake.Model{Adaptive: true})
			for _, over := range []API{APIMessages, APIResponses, APIChat} {
				b.edit(func(conn *Connection) {
					conn.API, conn.Cache = over, c.user
					conn.Models = map[string]Said{"loaf": {Prices: c.prices}}
				})
				chat := b.createSilent("")
				chat.asks("Bake")
				chat.closeAndCompare()
			}
			if got := b.ttls(); got != c.over {
				t.Errorf("the requests had %q", got)
			}
		})
	}
}

// Neither a model name alone nor a price for cache writes tells us that an
// OpenAI endpoint accepts a Messages field. Check the very first request.
func TestNoCacheProbeOnOpenAIAPIs(t *testing.T) {
	for name, c := range map[string]struct {
		prices *Prices
		body   string
	}{
		"unknown field": {nil, `{"error":{"message":"Unknown parameter: 'cache_control'.","code":"unknown_parameter"}}`},
		"nested field":  {charges, `{"error":{"message":"Extra inputs are not permitted, field: 'cache_control.type'"}}`},
	} {
		for _, over := range []API{APIResponses, APIChat} {
			t.Run(name+", "+string(over), func(t *testing.T) {
				b := newBakery(t, nil, yes)
				b.edit(func(conn *Connection) {
					conn.API = over
					conn.Models = map[string]Said{"loaf": {Prices: c.prices}}
				})
				b.silent(fake.Model{Lacks: []string{"cache_control"}, Refuses: fake.HTTPError{Status: 400, Body: c.body}})
				chat := b.createSilent("")
				chat.asks("Bake")
				chat.closeAndCompare()
				if sent := b.sentFields("cache_control", "prompt_cache_key"); sent != "p" {
					t.Errorf("fields in successive requests: %q, want only the prompt cache key in a single request", sent)
				}
			})
		}
	}
}

// A server may know the mark and not the time in it. Then only the time goes, whatever
// the server says of it, and the chat is still cached.
func TestAServerWithoutTheHour(t *testing.T) {
	yes := fake.Reply{fake.Text("Yes.")}
	for name, says := range map[string]string{
		"by its place": "cache_control.ttl: Extra inputs are not permitted",
		"by its kind":  "cache_control.ephemeral.ttl: Extra inputs are not permitted",
		"alone":        "unknown field `ttl`, expected `type`",
		"not at all":   "what?",
	} {
		for _, over := range []API{APIMessages, APIResponses, APIChat} {
			t.Run(name+", "+string(over), func(t *testing.T) {
				b := newBakery(t, nil, yes, yes, yes)
				b.edit(func(c *Connection) { c.API, c.Cache = over, CacheHour })
				b.silent(fake.Model{Adaptive: true, Lacks: []string{"cache_control.ttl"}, Refuses: fake.HTTPError{Status: 400, Body: fmt.Sprintf(`{"error":{"message":%q}}`, says)}})
				chat := b.createSilent("")
				chat.asks("Bake")
				chat.asks("Again")
				chat.closeAndCompare()
				b.createSilent("").asks("Slice")
				if got := b.ttls(); got != "1h|-|-|-" {
					t.Errorf("the requests had %q", got)
				}
			})
		}
	}
}

// What is kept for an hour costs twice the price of what isn't cached, unless a list
// says another price. Where writing is free it is too, and what nobody knows stays so.
func TestThePriceOfAnHour(t *testing.T) {
	u := log.Usage{Input: 1000, CacheRead: 10_000, CacheWrite: 3000, CacheWriteHour: 2000, Output: 100}
	for name, c := range map[string]struct {
		prices Prices
		want   string
	}{
		"by the rule": {*charges, "0.029"},
		"listed":      {Prices{Input: new(4.0), Output: new(20.0), CacheRead: new(0.2), CacheWrite: new(5.0), CacheWriteHour: new(6.0)}, "0.025"},
		"free":        {Prices{Input: new(4.0), Output: new(20.0), CacheRead: new(0.2), CacheWrite: new(0.0)}, "0.008"},
		"unknown":     {Prices{Input: new(4.0), Output: new(20.0), CacheRead: new(0.2)}, ""},
	} {
		got := ""
		if usd, ok := estimate(&c.prices, u.Input, u.Output, u.CacheRead, u.CacheWrite, u.CacheWriteHour); ok {
			got = fmt.Sprintf("%.4g", usd)
		}
		if got != c.want {
			t.Errorf("%s: it costs %q, not %q", name, got, c.want)
		}
	}
}

// Over the Messages API the server counts what it keeps for an hour. The others have no
// count for it, so all of it is taken for that if the server took the field.
func TestWhatIsKeptForAnHour(t *testing.T) {
	b := newBakery(t, nil)
	c := Connection{Name: "work", BaseURL: "https://bread.example", Models: map[string]Said{"loaf": {Prices: charges}}}
	for name, o := range map[string]struct {
		options log.Options
		want    int64
	}{
		"Messages":           {log.Options{API: "messages", Cache: "1h"}, 0},
		"Chat Completions":   {log.Options{API: "chat", Cache: "1h"}, 2000},
		"the default":        {log.Options{API: "chat"}, 0},
		"it refused the ttl": {log.Options{API: "chat", Cache: "1h", Without: []string{"cache_control.ttl"}}, 0},
	} {
		o.options.Model = "loaf"
		u := log.Usage{CacheWrite: 2000}
		b.price(&u, c, o.options)
		if u.CacheWriteHour != o.want || u.Estimate != (float64(o.want)*8+float64(2000-o.want)*5)/1e6 {
			t.Errorf("%s: %+v", name, u)
		}
	}
}

func TestNoOtherTimeForTheCache(t *testing.T) {
	if _, err := New(Config{Home: t.TempDir(), Cache: "2h"}); err == nil {
		t.Error("a program can ask for two hours")
	}
	b := newBakery(t, nil)
	if err := b.SaveConnection(Connection{Name: "shed", BaseURL: "https://bread.example", Cache: "2h"}); err == nil {
		t.Error("a connection can ask for two hours")
	}
	b.must(b.SaveConnection(Connection{Name: "shed", BaseURL: "https://bread.example", Cache: CacheHour}))
	all, err := b.again().Connections()
	b.must(err)
	if got := all[len(all)-1]; got.Name != "shed" || got.Cache != CacheHour {
		t.Errorf("it is %+v", got)
	}
}
