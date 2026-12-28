package deshi

import (
	"strings"
	"testing"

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
