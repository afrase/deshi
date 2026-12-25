package deshi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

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
				{ID: "loaf", Name: "loaf", Limits: Limits{Window: 10_000, Output: 2500}, Adaptive: new(false), Efforts: []string{}, Listed: true},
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
			if n := len(compactions(c.events())); n != 1 || strings.Contains(string(b.last().Body), `"thinking"`) || !strings.Contains(string(b.last().Body), `"max_tokens":2500,`) {
				t.Errorf("it was made shorter %d times, and %.200s was sent", n, b.last().Body)
			}
		})
	}
}

// Some servers refuse a request if the chat and the longest reply don't fit
// together. What a gateway says of the limits must not make a short chat fail
// there, also if its window is wrong and the user typed the right one.
func TestTheLongestReplyLeavesRoomForTheChat(t *testing.T) {
	for name, c := range map[string]struct {
		window, typed int
		told          fake.Model
	}{
		"most of the window": {65_536, 0, fake.Model{Window: 65_536, Output: 60_000}},
		"a typed window":     {60_000, 60_000, fake.Model{Window: 200_000, Output: 64_000}},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, func(config *Config) {
				config.HTTP = &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
					if r.Method != http.MethodPost {
						return http.DefaultTransport.RoundTrip(r)
					}
					body, err := io.ReadAll(r.Body)
					if err != nil {
						return nil, err
					}
					var sent struct {
						Longest int `json:"max_tokens"`
					}
					if err := json.Unmarshal(body, &sent); err != nil {
						return nil, err
					}
					if len(body)/4+sent.Longest > c.window {
						refusal := `{"error":{"code":"context_length_exceeded","message":"too long"}}`
						return &http.Response{StatusCode: http.StatusBadRequest, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(refusal))}, nil
					}
					r = r.Clone(r.Context())
					r.Body = io.NopCloser(bytes.NewReader(body))
					return http.DefaultTransport.RoundTrip(r)
				})}
			})
			c.told.ID, c.told.Silent = "loaf", true
			b.server.SetModels(c.told)
			b.server.SetInfo(fake.InfoDeployments)
			b.typeSize(int64(c.typed))
			if _, err := b.Refresh(t.Context(), "work"); err != nil {
				t.Fatal(err)
			}
			s, err := b.Create(t.Context(), b.folder, Options{Connection: "work", Model: "loaf"})
			b.must(err)
			chat := b.watch(s)
			for i := range 6 {
				b.server.Add(fake.Reply{fake.Text("Baked.")})
				chat.say(strings.Repeat("Bake rye. ", 1000))
				if end := chat.ends(i + 1); end.How != "done" {
					t.Fatalf("turn %d ended as %+v, %v", i+1, end, end.Error)
				}
			}
			if n := len(compactions(chat.events())); n != 0 {
				t.Errorf("it was made shorter %d times", n)
			}
		})
	}
}

// A Refresh that is called off while the gateway is asked for the limits changes
// nothing. If its time is up then, the list that was there in time is kept.
func TestARefreshThatEndsEarly(t *testing.T) {
	var hangs func() // called when the gateway is asked for the limits
	b := newBakery(t, func(c *Config) {
		c.HTTP = &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
			if hangs != nil && strings.HasSuffix(r.URL.Path, "/info") {
				hangs()
				<-r.Context().Done()
				return nil, r.Context().Err()
			}
			return http.DefaultTransport.RoundTrip(r)
		})}
	})
	loaf := fake.Model{ID: "loaf", Window: 100_000, Silent: true}
	b.server.SetModels(loaf)
	b.server.SetInfo(fake.InfoDeployments)
	if _, err := b.Refresh(t.Context(), "work"); err != nil {
		t.Fatal(err)
	}
	b.server.SetModels(loaf, fake.Model{ID: "bun", Silent: true})

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	hangs = cancel
	if models, err := b.Refresh(ctx, "work"); !errors.Is(err, context.Canceled) {
		t.Errorf("called off, it gave %+v, %v", models, err)
	}
	if models, err := b.Models("work"); err != nil || len(models) != 1 || models[0].Limits.Window != 100_000 {
		t.Errorf("then there is %+v, %v", models, err)
	}

	hangs = func() {}
	ctx, cancel = context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if models, err := b.Refresh(ctx, "work"); err != nil || len(models) != 2 {
		t.Errorf("out of time, it gave %+v, %v", models, err)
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
