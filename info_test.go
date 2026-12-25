package deshi

import (
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
)

// A gateway that lists models by their names alone has their sizes at another
// address. Then a chat is made shorter before the server refuses it.
func TestAGatewayHasTheLimitsElsewhere(t *testing.T) {
	for _, form := range []fake.Info{fake.InfoGroups, fake.InfoDeployments} {
		t.Run(string(form), func(t *testing.T) {
			b := newBakery(t, nil, fake.Reply{fake.Text("The user bakes.")}, fake.Reply{fake.Text("Baked.")})
			b.server.SetModels(
				fake.Model{ID: "loaf", Window: 10_000, Output: 4000, Silent: true, Refuses: fake.HTTPError{Status: 500}},
				fake.Model{ID: "bun", Window: 200_000, Output: 9000, Adaptive: true, Silent: true},
			)
			b.server.SetInfo(form)
			conn, err := b.connections.Get("work")
			b.must(err)
			conn.Limits = map[string]Limits{"bun": {Window: 50_000}}
			b.must(b.SaveConnection(conn))
			models, err := b.Refresh(t.Context(), "work")
			b.must(err)
			want := []Model{
				{ID: "loaf", Name: "loaf", Limits: Limits{Window: 10_000, Output: 4000}, Adaptive: new(false), Efforts: []string{}, Listed: true},
				{ID: "bun", Name: "bun", Limits: Limits{Window: 50_000, Output: 9000}, Efforts: all.Efforts},
			}
			if !reflect.DeepEqual(models, want) {
				t.Errorf("got  %+v\nwant %+v", models, want)
			}
			s, err := b.Create(t.Context(), b.folder, Options{Connection: "work", Model: "loaf"})
			b.must(err)
			c := b.watch(s)
			c.say(strings.Repeat("Bake rye. ", 2500))
			c.ends(1)
			if n := len(compactions(c.events())); n != 1 || strings.Contains(string(b.last().Body), `"thinking"`) || !strings.Contains(string(b.last().Body), `"max_tokens":4000,`) {
				t.Errorf("it was made shorter %d times, and %.200s was sent", n, b.last().Body)
			}
		})
	}
}

// The vendor's list is complete, whatever is missing in it.
func TestTheVendorIsOnlyAskedForItsList(t *testing.T) {
	var asked []string
	var kitchen string // the host that stands for the vendor's
	b := newBakery(t, func(c *Config) {
		c.HTTP = &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
			if r.URL.Hostname() == "api.anthropic.com" {
				asked = append(asked, r.URL.Path)
				r = r.Clone(r.Context())
				r.URL.Scheme, r.URL.Host = "http", kitchen
			}
			return http.DefaultTransport.RoundTrip(r)
		})}
	})
	conn, err := b.connections.Get("work")
	b.must(err)
	kitchen = strings.TrimPrefix(conn.BaseURL, "http://")
	b.must(b.SaveConnection(Connection{Name: "vendor", API: APIMessages}))
	b.must(b.SetKey("vendor", []byte(secret)))
	if models, err := b.Refresh(t.Context(), "vendor"); err != nil || len(models) != 2 || !slices.Equal(asked, []string{"/v1/models"}) {
		t.Errorf("got %+v, %v after %q", models, err, asked)
	}
}
