package deshi

import (
	"testing"
	"time"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
)

func TestAccountingAttempts(t *testing.T) {
	var rs []log.Record
	for i, b := range []log.Body{
		log.Session{}, log.Options{Connection: "mill", Model: "rye"}, log.Turn{Turn: 1, Cause: "c1"},
		log.Request{For: "turn"}, log.Void{Request: 4, Usage: &log.Usage{Input: 100, Cost: 0.1}},
		log.Request{For: "turn"}, log.Reply{Request: 6, Usage: &log.Usage{CacheRead: 90, CacheWrite: 10, Output: 35, Thinking: 20, Estimate: 0.2, PriceSource: "user"}},
		log.Command{Call: "c1"}, log.Result{Call: "c1", Took: 23}, log.Command{Call: "c2", Server: "mill"}, log.Result{Call: "c2", Took: 14, LookupMS: 3, StartupMS: 2}, log.Result{Call: "c3", LookupMS: 7},
		log.Request{For: "compact"}, log.Compact{Request: 13, Usage: &log.Usage{Output: 10, Free: true}},
		log.Request{For: "turn"}, log.Reply{Request: 15, Cut: true}, log.End{How: "stopped"},
	} {
		rs = append(rs, log.Record{N: int64(i + 1), Time: time.Unix(int64(i), 0), Body: b})
	}
	a := account(rs)
	want := Totals{Usage: Usage{Input: 100, Output: 45, CacheRead: 90, CacheWrite: 10, Thinking: 20, Cost: 0.1, Estimate: 0.2},
		Requests: 4, Estimated: 1, Missing: 1, Unpriced: 1, ModelMS: 4000, ShellMS: 23, MCPMS: 24}
	if a.Total != want || a.Providers["mill"] != want || a.Turns[0].Total != want {
		t.Fatalf("totals %+v", a)
	}
	turn := a.Turns[0]
	if turn.ElapsedMS != 14000 || turn.Cause != "c1" || !turn.Attempts[1].Retry || turn.Attempts[2].Status != "compact" || turn.Attempts[3].Status != "cut" {
		t.Fatalf("turn %+v", turn)
	}
}

func TestAccountingKeepsRewoundSpendOnlyInParent(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Text("done")}, fake.Reply{fake.Text("again")})
	c := b.create()
	c.asks("bake")
	before, err := c.AccountingAt(t.Context(), find(t, c.events(), func(Input) bool { return true }))
	b.must(err)
	if before.Total.Requests != 0 {
		t.Fatal("included a later request")
	}
	if _, err := c.AccountingAt(t.Context(), -1); err == nil {
		t.Fatal("invalid record accepted")
	}
	f := c.fork(0, "")
	f.asks("cool")
	c.rewind(find(t, c.events(), func(Input) bool { return true }))
	for _, chat := range []*chat{c, f} {
		_, a, err := chat.Snapshot(t.Context())
		b.must(err)
		if a.Total.Requests != 1 || len(a.Turns) != 1 || a.Turns[0].Title != map[bool]string{true: "bake", false: "cool"}[chat == c] || a.Turns[0].Rewound != (chat == c) || a.Turns[0].Attempts[0].Rewound != (chat == c) {
			t.Fatalf("account: %+v", a)
		}
	}
}

func TestATurnIsNamedByWhatBeganIt(t *testing.T) {
	for want, said := range map[string]log.Input{"": {Notes: []string{"it ended"}}, "Bake rye": {Text: "Bake\n rye"}} {
		var rs []log.Record
		for i, b := range []log.Body{log.Session{}, log.Turn{Turn: 1}, said, log.Input{Text: "and oats", Steered: true}} {
			rs = append(rs, log.Record{N: int64(i + 1), Body: b})
		}
		if got := account(rs).Turns[0].Title; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
