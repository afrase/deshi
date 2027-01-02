package engine

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/afrase/deshi/internal/connect"
	"github.com/afrase/deshi/internal/log"
)

func keptTheList(err error) bool {
	e, ok := errors.AsType[*Error](err)
	return ok && e.Kind == KindBroken && e.Message != ""
}

// Endpoints in the order Refresh tries them.
const (
	plainList   = "plain /v1/models"
	otherList   = "other /v1/models"
	deployments = "plain /v1/model/info"
	groups      = "plain /model_group/info"
)

// gateway maps requests to "STATUS BODY" or just the body for HTTP 200.
// Unlisted requests return 404.
type gateway map[string]string

func (s gateway) RoundTrip(r *http.Request) (*http.Response, error) {
	way := "plain "
	if r.Header.Get("Anthropic-Version") != "" {
		way = "other "
	}
	status, body := http.StatusOK, s[way+r.URL.Path+r.URL.Query().Get("after_id")]
	if body == "" {
		status = http.StatusNotFound
	} else if _, err := fmt.Sscanf(body, "%d ", &status); err == nil {
		body = body[4:]
	}
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func list(entries string) string { return `{"data":[` + entries + `]}` }

// with returns a copy of s with the replies in more.
func (s gateway) with(more gateway) gateway {
	all := gateway{}
	for _, from := range []gateway{s, more} {
		maps.Copy(all, from)
	}
	return all
}

// said gives the models of a connection, a word each.
func (b *bakery) said(connection string) string {
	b.t.Helper()
	models, err := b.Models(connection)
	b.must(err)
	var all []string
	for _, m := range models {
		efforts := "?"
		if m.EffortsFrom == FromServer {
			efforts = strings.Join(m.Efforts, "+")
		}
		all = append(all, fmt.Sprintf("%s:%d:%s", m.Name, m.Limits.Window, efforts))
	}
	return strings.Join(all, " ")
}

const (
	loafEntry = `{"id":"loaf"}`
	bunEntry  = `{"id":"bun"}`
	loafInfo  = `{"model_name":"loaf","model_info":{"max_input_tokens":100000,"supported_reasoning_efforts":["low"]}}`
	bunInfo   = `{"model_name":"bun","model_info":{"max_input_tokens":50000,"supports_reasoning":false}}`
)

// market supplies limits separately from the model list.
var market = gateway{plainList: list(loafEntry + "," + bunEntry), deployments: list(loafInfo + "," + bunInfo)}

// An incomplete reply must not erase saved models or details. A complete
// reply can remove either.
func TestARefreshKeepsWhatAServerFailsToSay(t *testing.T) {
	const before = "loaf:100000:low bun:50000:"
	for name, c := range map[string]struct {
		answers gateway
		want    string // "" for an error and the list as it was
	}{
		"nothing":                               {market.with(gateway{plainList: list("")}), ""},
		"none for a chat":                       {market.with(gateway{plainList: list(`{"id":"loaf","mode":"embedding"}`)}), ""},
		"none for a chat, as it says elsewhere": {gateway{plainList: list(loafEntry), deployments: list(`{"model_name":"loaf","model_info":{"mode":"embedding"}}`)}, ""},
		"entries without an id":                 {market.with(gateway{plainList: list(`{"name":"loaf"},7`)}), ""},
		"one of them without":                   {market.with(gateway{plainList: list(loafEntry + `,{"id":7}`)}), ""},
		"one more, without":                     {market.with(gateway{plainList: list(loafEntry + "," + bunEntry + ",null")}), before},
		"more, and no way to it":                {market.with(gateway{plainList: `{"data":[` + loafEntry + `],"has_more":true}`}), ""},
		"more, but all known is here":           {market.with(gateway{plainList: `{"data":[` + loafEntry + "," + bunEntry + `],"has_more":true}`}), before},
		"the same page again": {market.with(gateway{
			plainList: `{"data":[` + loafEntry + `],"has_more":true,"last_id":"loaf"}`, plainList + "loaf": `{"data":[` + loafEntry + `],"has_more":true,"last_id":"loaf"}`,
		}), ""},
		"two pages": {market.with(gateway{
			plainList: `{"data":[` + loafEntry + `],"has_more":true,"last_id":"loaf"}`, plainList + "loaf": list(bunEntry),
		}), before},
		"an odd field hides one":  {market.with(gateway{plainList: list(loafEntry + `,{"id":"bun","endpoints":[{"url":"/v1/messages"}]}`)}), ""},
		"an odd field of another": {market.with(gateway{plainList: list(loafEntry + `,{"id":"rye","endpoints":[{"url":"/v1/messages"}]}`)}), "loaf:100000:low"},

		"failed details":        {market.with(gateway{deployments: `500 {}`}), ""},
		"refused details":       {market.with(gateway{deployments: `401 {}`}), ""},
		"half of the details":   {market.with(gateway{deployments: `{"data":[` + loafInfo}), ""},
		"odd details":           {market.with(gateway{deployments: list(loafInfo + `,{"model_name":"bun","model_info":"big"}`)}), ""},
		"odd details of nobody": {market.with(gateway{deployments: list(loafInfo + "," + bunInfo + `,{"model_name":7}`)}), before},
		"a limit is no number":  {market.with(gateway{deployments: list(`{"model_name":"loaf","model_info":{"max_input_tokens":"oops","supported_reasoning_efforts":["low"]}},` + bunInfo)}), ""},
		"efforts are no list":   {market.with(gateway{deployments: list(`{"model_name":"loaf","model_info":{"max_input_tokens":100000,"supported_reasoning_efforts":7}},` + bunInfo)}), ""},
		"efforts of no kind":    {market.with(gateway{deployments: list(`{"model_name":"loaf","model_info":{"max_input_tokens":100000,"supported_reasoning_efforts":[42]}},` + bunInfo)}), ""},
		"an odd path hides one": {market.with(gateway{deployments: list(`{"model_name":"loaf","model_info":{"supported_endpoints":[42]}},` + bunInfo)}), ""},
		"an odd price": {market.with(gateway{
			deployments: list(`{"model_name":"loaf","model_info":{"max_input_tokens":100000,"input_cost_per_token":"oops","supported_reasoning_efforts":["low"]}},` + bunInfo),
		}), before}, // the saved list had no price to lose
		"details without one": {market.with(gateway{deployments: list(loafInfo)}), ""},
		"details of none":     {market.with(gateway{deployments: list("")}), ""},
		"one without limits":  {market.with(gateway{deployments: list(loafInfo + `,{"model_name":"bun","model_info":{"max_input_tokens":null,"supports_reasoning":false}}`)}), "loaf:100000:low bun:0:"},
		"the other place has them": {market.with(gateway{
			deployments: `500 {}`, groups: list(`{"model_group":"loaf","max_input_tokens":100000,"supported_reasoning_efforts":["low"]},{"model_group":"bun","max_input_tokens":50000,"supports_reasoning":false}`),
		}), before},
		"the other place has one": {market.with(gateway{
			deployments: `500 {}`, groups: list(`{"model_group":"loaf","max_input_tokens":100000,"supported_reasoning_efforts":["low"]}`),
		}), ""},
		"one place fails, and it isn't needed": {market.with(gateway{otherList: `500 {}`}), before},
		"failed details of one that is gone":   {market.with(gateway{plainList: list(loafEntry), deployments: list(loafInfo), otherList: `500 {}`}), "loaf:100000:low"},

		"one is gone":         {market.with(gateway{plainList: list(bunEntry)}), "bun:50000:"},
		"one is new":          {market.with(gateway{plainList: list(loafEntry + "," + bunEntry + `,{"id":"rye"}`)}), before + " rye:0:?"},
		"no effort any more":  {market.with(gateway{deployments: list(`{"model_name":"loaf","model_info":{"max_input_tokens":100000,"supported_reasoning_efforts":[]}},` + bunInfo)}), "loaf:100000: bun:50000:"},
		"no details any more": {gateway{plainList: market[plainList]}, "loaf:0:? bun:0:?"},
		"not for a GET":       {market.with(gateway{deployments: `405 {}`, groups: `501 {}`}), "loaf:0:? bun:0:?"},
	} {
		t.Run(name, func(t *testing.T) {
			now := market
			b := newBakery(t, func(config *Config) {
				config.HTTP = &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) { return now.RoundTrip(r) })}
			})
			for _, connection := range []string{"work", "garden"} {
				b.must(b.SaveConnection(Connection{Name: connection, BaseURL: "https://market.example", KeyEnv: "PATH"}))
				if _, err := b.Refresh(t.Context(), connection); err != nil || b.said(connection) != before {
					t.Fatalf("%s begins with %s, %v", connection, b.said(connection), err)
				}
			}
			conn, err := b.connections.Get("work")
			b.must(err)
			b.keep(conn, "loaf", APIChat, connect.Found{Without: []string{"store"}})
			b.refused.learn(log.Options{API: string(APIMessages), URL: conn.Address(), Model: "loaf", Adaptive: true}, log.Options{})
			learned := func() bool {
				l, err := b.Listing(conn)
				b.must(err)
				return len(l.Found["loaf"][APIChat].Without) == 1 && b.refused.of(log.By{string(APIMessages), conn.Address(), "loaf"}).thinking
			}

			now = c.answers
			models, err := b.Refresh(t.Context(), "work")
			if c.want == "" && (!keptTheList(err) || models != nil || b.said("work") != before || !learned()) {
				t.Errorf("got %+v, %v, and now there is %s", models, err, b.said("work"))
			}
			if c.want != "" && (err != nil || b.said("work") != c.want || learned()) {
				t.Errorf("got %v, and now there is %s, want %s", err, b.said("work"), c.want)
			}
			now = market
			if _, err := b.Refresh(t.Context(), "work"); err != nil || b.said("work") != before || learned() {
				t.Errorf("the next one gave %v, and now there is %s", err, b.said("work"))
			}
			if got := b.said("garden"); got != before {
				t.Errorf("the other connection has %s", got)
			}
		})
	}
}

// The first list can be partial. A different server or account may offer
// different models, so its first list gets the same treatment.
func TestARefreshWithNothingToCompare(t *testing.T) {
	half := `{"data":[` + bunEntry + `],"has_more":true}`
	for name, change := range map[string]func(*bakery, *Connection) error{
		"another key":      func(b *bakery, c *Connection) error { return b.SetKey(c.Name, []byte("another")) },
		"another variable": func(b *bakery, c *Connection) error { c.KeyEnv = "HOME"; return b.SaveConnection(*c) },
		"another header": func(b *bakery, c *Connection) error {
			c.Headers = map[string]string{"X-Team": "rye"}
			return b.SaveConnection(*c)
		},
		"another address": func(b *bakery, c *Connection) error {
			c.BaseURL = "https://market.example/v1"
			return b.SaveConnection(*c)
		},
	} {
		for _, answer := range []string{half, list("")} {
			now := market
			b := newBakery(t, func(config *Config) {
				config.Env = func(string) []string { return []string{"HOME=oat"} }
				config.HTTP = &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) { return now.RoundTrip(r) })}
			})
			c := Connection{Name: "garden", BaseURL: "https://market.example"}
			b.must(b.SaveConnection(c))
			b.must(b.SetKey(c.Name, []byte("first")))
			now = gateway{plainList: half}
			if _, err := b.Refresh(t.Context(), c.Name); err != nil || b.said(c.Name) != "bun:0:?" {
				t.Errorf("the first list: %s, %v", b.said(c.Name), err)
			}
			now = market
			_, err := b.Refresh(t.Context(), c.Name)
			b.must(err)
			b.must(b.SaveConnection(c)) // which changes nothing
			now = gateway{plainList: answer}
			if _, err := b.Refresh(t.Context(), c.Name); !keptTheList(err) {
				t.Errorf("before the change: %v", err)
			}
			b.must(change(b, &c))
			if models, err := b.Refresh(t.Context(), c.Name); err != nil || len(models) > 1 {
				t.Errorf("%s: got %+v, %v", name, models, err)
			}
		}
	}
}

// Some servers reject every request for extra details. They must still be
// able to remove details they supplied in the main list.
func TestARefreshWithoutPlacesForDetails(t *testing.T) {
	const sized = `{"id":"loaf","context_length":100000,"capabilities":{"effort":{"supported":true,"low":{"supported":true}}}}`
	refuses := gateway{otherList: `401 {}`, deployments: `401 {}`, groups: `<title>Sign in</title>`}
	now := market
	b := newBakery(t, func(config *Config) {
		config.HTTP = &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) { return now.RoundTrip(r) })}
	})
	b.must(b.SaveConnection(Connection{Name: "garden", BaseURL: "https://market.example", KeyEnv: "PATH"}))
	for _, step := range []struct{ entries, want string }{
		{sized, "loaf:100000:low"},
		{`{"id":"loaf","context_length":"oops"},` + bunEntry, ""},
		{`{"id":"loaf","context_length":100000,"capabilities":{"effort":{"supported":"yes"}}}`, ""},
		{`{"id":"loaf","context_length":100000,"reasoning":{"supported_efforts":[42]}}`, ""},
		{`{"id":"loaf","context_length":100000,"supported_parameters":[42]}`, ""},
		{`{"id":"loaf","context_length":100000,"reasoning":{"supported_efforts":["low","high"]},"supported_endpoints":["/v1/responses","/v1/messages"]}`, "loaf:100000:low+high"},
		{`{"id":"loaf","context_length":100000,"reasoning":{"supported_efforts":["low",42]},"supported_endpoints":["/v1/responses","/v1/messages"]}`, ""},
		{`{"id":"loaf","context_length":100000,"reasoning":{"supported_efforts":["low","high"]},"supported_endpoints":["/v1/responses",42]}`, ""},
		{`{"id":"loaf","context_length":100000,"reasoning":{"supported_efforts":["low","high",42]},"supported_endpoints":["/v1/responses","/v1/messages"]}`, "loaf:100000:low+high"},
		{`{"id":"loaf","context_length":100000,"reasoning":{"supported_efforts":[]}}`, "loaf:100000:"},
		{loafEntry + "," + bunEntry, "loaf:0:? bun:0:?"},
	} {
		before := b.said("garden")
		now = refuses.with(gateway{plainList: list(step.entries)})
		_, err := b.Refresh(t.Context(), "garden")
		if got := b.said("garden"); step.want == "" && (!keptTheList(err) || got != before) || step.want != "" && (err != nil || got != step.want) {
			t.Errorf("%s: got %s, %v", step.entries, got, err)
		}
	}
}

// A reply to a request with the old key may list models the new key cannot access.
func TestTheKeyChangesDuringARefresh(t *testing.T) {
	var meanwhile func()
	b := newBakery(t, func(config *Config) {
		config.HTTP = &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
			if meanwhile != nil {
				meanwhile()
			}
			return market.RoundTrip(r)
		})}
	})
	b.must(b.SaveConnection(Connection{Name: "garden", BaseURL: "https://market.example"}))
	b.must(b.SetKey("garden", []byte("first")))
	for _, same := range []bool{true, false} {
		meanwhile = func() {
			key := "first"
			if !same {
				key = "second"
			}
			b.must(b.SetKey("garden", []byte(key)))
		}
		if _, err := b.Refresh(t.Context(), "garden"); (err == nil) != same {
			t.Errorf("with the same key %v: %v", same, err)
		}
	}
	meanwhile = nil
	if _, err := b.Refresh(t.Context(), "garden"); err != nil {
		t.Error(err)
	}
}

// Another program may change the key. This one must not ask with the old key and keep
// the reply as the list for the new one.
func TestAnotherProgramChangesTheKey(t *testing.T) {
	b := newBakery(t, func(config *Config) {
		config.HTTP = &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("Authorization") == "Bearer second" {
				return gateway{plainList: list(`{"id":"rye"}`)}.RoundTrip(r)
			}
			return market.RoundTrip(r)
		})}
	})
	other := b.again()
	b.must(b.SaveConnection(Connection{Name: "garden", BaseURL: "https://market.example"}))
	b.must(b.SetKey("garden", []byte("first")))
	for _, step := range []struct{ name, key, want string }{
		{"no change", "", "loaf:100000:low bun:50000:"},
		{"another key", "second", "rye:0:?"},
		{"the first key again", "first", "loaf:100000:low bun:50000:"},
	} {
		if step.key != "" {
			b.must(other.SetKey("garden", []byte(step.key)))
		}
		if _, err := b.Refresh(t.Context(), "garden"); err != nil || b.said("garden") != step.want {
			t.Errorf("after %s: %s, %v", step.name, b.said("garden"), err)
		}
	}
}

// A ChatGPT connection stays with its first account, so signing in again
// does not invalidate the saved list.
func TestARefreshAfterAnotherSignIn(t *testing.T) {
	b, o := planned(t)
	b.must(b.SignInChatGPT(t.Context(), plan, o.Browser))
	c, err := b.connections.Get(plan)
	b.must(err)
	if err := b.connections.SaveListing(c, connect.Listing{}); !errors.Is(err, connect.ErrLostAll) {
		t.Errorf("an empty list: %v", err)
	}
	b.must(b.connections.SaveListing(c, connect.Listing{Models: []Model{{ID: "rye"}}}))
	if models, err := b.Models(plan); err != nil || len(models) != 1 || models[0].ID != "rye" {
		t.Errorf("a whole one: %+v, %v", models, err)
	}
	if models, err := b.Refresh(t.Context(), plan); err != nil || len(models) != 2 {
		t.Errorf("the next refresh: %+v, %v", models, err)
	}
}
