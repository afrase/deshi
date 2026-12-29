package engine

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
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
	b.price(&u, c, log.Options{Model: "mill/loaf"})
	if u.Estimate != 0.011 || u.PriceSource != "catalog" || u.Cost != 0 {
		t.Fatalf("catalog: %+v", u)
	}
	c.Models = map[string]Said{"mill/loaf": {Prices: &Prices{Input: new(1.0), Output: new(2.0), CacheRead: new(0.0)}}}
	u = base
	b.price(&u, c, log.Options{Model: "mill/loaf"})
	if u.PriceSource != "" {
		t.Fatal("a missing write price was taken as zero")
	}
	u.CacheWrite = 0
	b.price(&u, c, log.Options{Model: "mill/loaf"})
	if u.Estimate != 0.002 || u.PriceSource != "user" {
		t.Fatalf("user: %+v", u)
	}
	for _, n := range []string{"0", "0.12"} {
		u = base
		u.ReadCost([]byte(n))
		b.price(&u, c, log.Options{Model: "mill/loaf"})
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
	c.Account = AccountChatGPT
	if p, source := b.prices(c, "rye-fast", "rye-5"); p == nil || *p.Input != 5 || source != pricedByCatalog {
		t.Errorf("the plan didn't use the served model's API rate: %+v from %q", p, source)
	}
}

func TestAPIPriceOnAPlan(t *testing.T) {
	b, _ := planned(t, fake.Reply{fake.Text("Rye.")})
	c, err := b.connections.Get(plan)
	b.must(err)
	list := newLibrary(t)
	list.text = fmt.Sprintf(`{
		"mill": {"models": {"baker-1": {"cost": {"input": 2, "output": 3}}}},
		"club": {"api": %q, "models": {"baker-1": {"canonical_model_id": "mill/baker-1", "cost": {"input": 0, "output": 0}}}}
	}`, c.Address())
	config := b.config
	list.use(&config)
	b = b.another(config)
	b.must(b.RefreshCatalog(t.Context()))
	chat := b.onPlan()
	chat.asks("Bake rye.")
	if count(chat.closeAndCompare(), func(r Reply) bool {
		u := r.Usage
		return u != nil && u.Input > 0 && u.Cost == 0 && !u.Free && u.PriceSource == pricedByCatalog &&
			u.Estimate == float64(2*u.Input+3*u.Output)/1_000_000
	}) != 1 {
		t.Error("no reply with the estimated API cost")
	}

	// Listed and user rates still take precedence over the catalog on a plan.
	listed, err := b.connections.Listing(c)
	b.must(err)
	listed.Models = []Model{{ID: "baker-1", Prices: &Prices{Input: new(5.0)}}}
	b.must(b.connections.SaveListing(c, listed))
	u := log.Usage{Input: 1_000_000}
	b.price(&u, c, log.Options{Model: "baker-1"})
	if u.PriceSource != pricedByServer || u.Estimate != 5 {
		t.Errorf("listed: %+v", u)
	}
	c.Models = map[string]Said{"baker-1": {Prices: &Prices{Input: new(0.0)}}}
	u = log.Usage{Input: 1_000_000}
	b.price(&u, c, log.Options{Model: "baker-1"})
	if u.PriceSource != pricedByUser || u.Estimate != 0 {
		t.Errorf("user: %+v", u)
	}

	// The server's report still wins, even when the amount is zero.
	for _, cost := range []string{"0", "0.12"} {
		u := log.Usage{Input: 1_000_000}
		u.ReadCost([]byte(cost))
		want := u
		b.price(&u, c, log.Options{Model: "baker-1"})
		if u != want {
			t.Errorf("the estimate replaced the report: %+v", u)
		}
	}
}

func TestCatalogEstimator(t *testing.T) {
	list := newLibrary(t)
	list.text = `{"mill": {"models": {
		"rye-2.1": {"cost": {"input": 2, "output": 4, "cache_read": 0.2, "cache_write": 3}},
		"loaf": {"cost": {"input": 1, "cache_read": 0}},
		"odd": {"cost": {"input": "one"}}, "below": {"cost": {"input": -1}},
		"high": {"cost": {"input": 1e308}}
	}}}`
	b := newBakery(t, list.use)
	b.must(b.WaitForCatalog(t.Context()))
	price := b.CatalogEstimator()
	if price == nil {
		t.Fatal("no estimator")
	}
	for _, c := range []struct {
		model                string
		in, out, read, write int64
		usd                  float64
		ok                   bool
	}{
		{"RYE-2-1", 1000, 500, 5000, 2000, 0.011, true},
		{"mill/rye-2.1", 0, 0, 0, 1_000_000, 3, true},
		{"loaf", 0, 0, 100, 0, 0, true},
		{"loaf", 1_000_000, 0, 0, 0, 1, true},
		{"loaf", 12, 1, 0, 0, 0, false},
		{"loaf", 12, 0, 0, 1, 0, false},
		{"rye-2.1", 0, 0, 0, 0, 0, false},
		{"rye-2.1", 10, 20, -1, 0, 0, false},
		{"odd", 1, 0, 0, 0, 0, false},
		{"below", 1, 0, 0, 0, 0, false},
		{"high", 2, 0, 0, 0, 0, false},
		{"", 1, 0, 0, 0, 0, false},
		{"mill//loaf", 1, 0, 0, 0, 0, false},
		{"nobody/loaf", 1, 0, 0, 0, 0, false},
		{"rye-latest", 1, 0, 0, 0, 0, false},
	} {
		if got, ok := price(c.model, c.in, c.out, c.read, c.write); got != c.usd || ok != c.ok {
			t.Errorf("%+v: got %v, %t", c, got, ok)
		}
	}
}

func TestCatalogEstimatorSnapshot(t *testing.T) {
	list := newLibrary(t)
	list.text = `{"mill": {"models": {"loaf": {"cost": {"input": 2}}}}}`
	var off atomic.Bool
	var checks atomic.Int64
	b := newBakery(t, func(c *Config) {
		list.use(c)
		c.UseCatalog = func() bool {
			checks.Add(1)
			return !off.Load()
		}
	})
	b.must(b.WaitForCatalog(t.Context()))
	price := b.CatalogEstimator()
	if price == nil {
		t.Fatal("no estimator")
	}
	off.Store(true)
	if b.CatalogEstimator() != nil {
		t.Error("got an estimator while disabled")
	}
	u := log.Usage{Input: 1_000_000}
	b.price(&u, Connection{Account: AccountChatGPT}, log.Options{Model: "loaf"})
	if u.PriceSource != "" {
		t.Errorf("priced a plan while disabled: %+v", u)
	}
	b.forgets()
	off.Store(false)
	if b.CatalogEstimator() != nil {
		t.Error("got an estimator without a cached catalog")
	}

	// The snapshot needs neither the file nor the host's settings.
	before := checks.Load()
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() {
			if usd, ok := price("loaf", 1_000_000, 0, 0, 0); !ok || usd != 2 {
				t.Errorf("the snapshot changed: %v, %t", usd, ok)
			}
		})
	}
	all.Wait()
	if checks.Load() != before || list.asked.Load() != 1 {
		t.Error("the snapshot called the host or fetched the catalog")
	}
}
