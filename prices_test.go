package deshi

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
)

func TestPriceSources(t *testing.T) {
	list := newLibrary(t)
	list.text = strings.Replace(publicList, `"reasoning": true`, `"reasoning": true, "cost":{"input":2,"output":4,"cache_read":0.2,"cache_write":3}`, 1)
	b := newBakery(t, list.use)
	b.must(b.RefreshCatalog(t.Context()))
	c := Connection{Name: "work", BaseURL: "https://bread.example"}
	base := log.Usage{Input: 1000, CacheRead: 5000, CacheWrite: 2000, Output: 500, Thinking: 400}
	u := base
	b.price(&u, c, "mill/loaf")
	if u.Estimate != 0.011 || u.PriceSource != "catalog" || u.Cost != 0 {
		t.Fatalf("catalog: %+v", u)
	}
	c.Models = map[string]Said{"mill/loaf": {Prices: &Prices{Input: new(1.0), Output: new(2.0), CacheRead: new(0.0)}}}
	u = base
	b.price(&u, c, "mill/loaf")
	if u.PriceSource != "" {
		t.Fatal("a missing write price was taken as zero")
	}
	u.CacheWrite = 0
	b.price(&u, c, "mill/loaf")
	if u.Estimate != 0.002 || u.PriceSource != "user" {
		t.Fatalf("user: %+v", u)
	}
	for _, n := range []string{"0", "0.12"} {
		u = base
		u.ReadCost([]byte(n))
		b.price(&u, c, "mill/loaf")
		if u.PriceSource != "" || u.Free != (n == "0") || !u.Free && u.Cost != 0.12 {
			t.Fatalf("reported: %+v", u)
		}
	}
}

// An alias is in no public list. What it costs is what the server lists, else the
// price of the model that its reply names. Else nobody knows it.
func TestThePriceOfAnAlias(t *testing.T) {
	const cost = `"release_date": "%s", "cost": {"input": %d, "output": %[2]d, "cache_read": %[2]d, "cache_write": %[2]d}`
	list := newLibrary(t)
	list.text = `{"mill": {"models": {
		"rye-5": {` + fmt.Sprintf(cost, "2026-05-01", 5) + `},
		"rye-6": {` + fmt.Sprintf(cost, "2026-06-01", 6) + `}}}}`
	for _, api := range []API{APIMessages, APIResponses, APIChat} {
		for _, c := range []struct {
			name, serves string
			costs        map[string]float64
			rate         float64
			source       string
		}{
			{"listed", "rye-5", map[string]float64{"input_cost_per_token": 7e-6, "output_cost_per_token": 7e-6, "cache_read_input_token_cost": 7e-6, "cache_creation_input_token_cost": 7e-6}, 7, "listed"},
			{"named in the reply", "mill/rye-5", nil, 5, "catalog"},
			{"named by nobody", "", nil, 0, ""},
			{"another name nobody knows", "bun", nil, 0, ""},
		} {
			t.Run(string(api)+", "+c.name, func(t *testing.T) {
				b := newBakery(t, list.use, fake.Reply{fake.Text("Baked.")})
				b.server.SetModels(fake.Model{ID: "mill/rye-latest", Silent: true, Serves: c.serves, Costs: c.costs})
				b.server.SetInfo(fake.InfoDeployments)
				conn, err := b.connections.Get("work")
				b.must(err)
				conn.API = api
				b.must(b.SaveConnection(conn))
				_, err = b.Refresh(t.Context(), "work")
				b.must(err)
				b.must(b.WaitForCatalog(t.Context()))
				s, err := b.Create(t.Context(), b.folder, Options{Connection: "work", Model: "mill/rye-latest"})
				b.must(err)
				w := b.watch(s)
				w.say("Bake rye.")
				w.ends(1)
				var u *Usage
				for _, e := range w.events() {
					if r, ok := e.Body.(Reply); ok {
						u = r.Usage
					}
				}
				if u == nil {
					t.Fatal("no usage")
				}
				want := float64(u.Input+u.Output+u.CacheRead+u.CacheWrite) * c.rate / 1_000_000
				if math.Abs(u.Estimate-want) > 1e-12 || u.Input == 0 || u.PriceSource != c.source || u.Model != c.serves {
					t.Errorf("%+v, want %v", *u, want)
				}
			})
		}
	}
}

func TestAProvidersOwnPriceComesFirst(t *testing.T) {
	list := newLibrary(t)
	list.text = `{
		"shop": {"api": "https://shop.test/v1", "models": {"rye-fast": {"cost": {"input": 1}}, "rye-6": {"cost": {"input": 6}}}},
		"mill": {"models": {"rye-5": {"cost": {"input": 5}}}}}`
	b := newBakery(t, list.use)
	b.must(b.WaitForCatalog(t.Context()))
	c := Connection{Name: "shop", BaseURL: "https://shop.test/v1"}
	for _, x := range []struct {
		id, served string
		want       float64
	}{{"rye-fast", "mill/rye-5", 1}, {"rye-fast", "rye-6", 6}, {"rye-latest", "mill/rye-5", 5}, {"mill/rye-5", "", 5}} {
		if p, source := b.prices(c, x.id, x.served); p == nil || *p.Input != x.want || source != pricedByCatalog {
			t.Errorf("%+v: got %+v from %q", x, p, source)
		}
	}
	c.Account = "loaf"
	if p, _ := b.prices(c, "rye-fast", ""); p != nil {
		t.Errorf("a plan has the price %+v", p)
	}
}
