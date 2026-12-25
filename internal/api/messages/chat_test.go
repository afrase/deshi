package messages

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// chat keeps a log as a session would, and asks the next request of what is
// read back from it.
type chat struct {
	t       *testing.T
	adapter *Adapter
	dir     string
	log     *log.Log
	options log.Options
	calls   int
}

func begin(t *testing.T, a *Adapter) *chat {
	t.Helper()
	l, _, err := log.Create(t.TempDir(), log.Session{System: "You bake.", Tools: []log.Tool{tool}})
	if err != nil {
		t.Fatal(err)
	}
	c := &chat{t: t, adapter: a, dir: l.Dir(), log: l, options: log.Options{API: "messages", Model: "baker-1"}}
	t.Cleanup(func() { _ = c.log.Close() })
	c.write(c.options)
	return c
}

func (c *chat) write(bodies ...log.Body) {
	c.t.Helper()
	for _, b := range bodies {
		if _, err := c.log.Append(b); err != nil {
			c.t.Fatal(err)
		}
	}
}

// ask closes the log, opens it again and asks for a reply.
func (c *chat) ask() log.Reply {
	c.t.Helper()
	if err := c.log.Close(); err != nil {
		c.t.Fatal(err)
	}
	l, records, err := log.Open(c.dir)
	if err != nil {
		c.t.Fatal(err)
	}
	c.log = l
	next, err := view.Build(records)
	if err != nil {
		c.t.Fatal(err)
	}
	reply, err := ask(c.t, c.adapter, api.Request{Chat: next, Model: "baker-1", Adaptive: true, Image: loadImage})
	if err != nil {
		c.t.Fatal(err)
	}
	reply.By = log.By{c.options.API, c.options.URL, c.options.Model}
	came := reply
	came.Calls = slices.Clone(reply.Calls)
	for i := range reply.Calls {
		c.calls++
		call := &reply.Calls[i]
		call.Call = fmt.Sprintf("c%d", c.calls)
		if !json.Valid(call.Input) { // as a session does it
			call.Input, call.Bad = nil, string(call.Input)
		}
	}
	c.write(reply)
	for _, call := range reply.Calls {
		c.write(log.Result{Call: call.Call, How: log.HowEnded, Text: "[done]"})
	}
	return came
}

// Calls that were cut or make no sense are logged, read back and sent
// again. The server checks that every block is still the one it sent.
func TestBadCallsGoBack(t *testing.T) {
	s := fake.New(
		fake.Reply{fake.Thinking("Hm"), fake.Text("I write it."), fake.Arguments(`{"command":"cat > loa`), fake.Length},
		fake.Reply{fake.Thinking("Again"), fake.Arguments(`["ls"]`), fake.Arguments(`{"cmd": "ls"}`), fake.Arguments(``), fake.Command{Command: "ls"}},
		fake.Reply{fake.Redacted{}, fake.Text("Done")},
		fake.Reply{fake.Text("Bye")},
	)
	c := begin(t, connect(t, s))
	c.write(log.Input{Text: "Bake", Images: []log.Image{{File: "img/loaf.png", Type: "image/png", Bytes: 9}}})
	var inputs []string
	for range 3 {
		reply := c.ask()
		for _, call := range reply.Calls {
			inputs = append(inputs, string(call.Input))
		}
	}
	c.write(log.Input{Text: "Thanks"})
	c.ask()
	if want := []string{`{"command":"cat > loa`, `["ls"]`, `{"cmd": "ls"}`, `{}`, `{"command":"ls"}`}; !reflect.DeepEqual(inputs, want) {
		t.Errorf("got  %q\nwant %q", inputs, want)
	}
	before := ""
	for i, r := range s.Requests() {
		_, messages, _ := strings.Cut(string(r.Body), `"messages":[`)
		messages = strings.TrimSuffix(messages, "]}")
		if !strings.HasPrefix(messages, before) {
			t.Errorf("request %d changed what was sent before:\n%s\n%s", i+1, before, messages)
		}
		before = messages
	}
}

// After a shrink no block of thinking may go back, of whatever type.
func TestThinkingIsLeftOut(t *testing.T) {
	s := fake.New(
		fake.Reply{fake.Thinking("Hm"), fake.Redacted{}, fake.Text("Yes"), fake.Command{Command: "ls"}},
		fake.Reply{fake.Text("Done")},
	)
	c := begin(t, connect(t, s))
	c.write(log.Input{Text: "Bake"})
	c.ask()
	c.write(log.Shrink{Drop: []log.Drop{{N: 5, Text: "[left out]"}}})
	c.ask()
	if body := string(s.Requests()[1].Body); strings.Contains(body, "signature") || strings.Contains(body, "redacted") {
		t.Errorf("sent %s", body)
	}
}

func TestTheServerTakesARequestWithAll(t *testing.T) {
	s := fake.New(fake.Reply{fake.Text("Yes")})
	s.SetModels(fake.Model{ID: "baker-1", Output: 64_000, Adaptive: true, Efforts: []string{"high"}})
	r := fullRequest()
	r.NoCalls = true
	// Its blocks are invented, and a call is in it twice.
	r.Chat.Messages = append(r.Chat.Messages[:1], r.Chat.Messages[3:]...)
	r.Chat.Messages[1].Reply.Raw = nil
	if _, err := ask(t, connect(t, s), r); err != nil {
		t.Error(err)
	}
}

func TestModels(t *testing.T) {
	s := fake.New()
	a := connect(t, s)
	s.SetModels(
		fake.Model{ID: "baker-1", Name: "Baker", Window: 1_000_000, Output: 128_000, Adaptive: true, Efforts: []string{"max", "low", "high"}},
		fake.Model{ID: "baker-0", Window: 200_000, Efforts: []string{}},
	)
	got, err := a.Models(t.Context())
	want := []api.Model{
		{ID: "baker-1", Name: "Baker", Window: 1_000_000, Output: 128_000, Adaptive: new(true), Efforts: []string{"low", "high", "max"}},
		{ID: "baker-0", Name: "baker-0", Window: 200_000, Adaptive: new(false), Efforts: []string{}},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v, %v\nwant %+v", got, err, want)
	}
	many := make([]fake.Model, 2100)
	for i := range many {
		many[i].ID = fmt.Sprintf("baker-%d", i)
	}
	s.SetModels(many...)
	if got, err := a.Models(t.Context()); err != nil || len(got) != 2100 || got[2099].ID != many[2099].ID {
		t.Errorf("got %d models, %v", len(got), err)
	}
	s.SetModels()
	if _, err := a.Models(t.Context()); err == nil {
		t.Error("a server without a list has to give an error")
	}
}

// connectTo gives an adapter for a server that answers all with one text.
func connectTo(t *testing.T, answer string) *Adapter {
	t.Helper()
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(answer)) }))
	t.Cleanup(web.Close)
	client := api.NewClient()
	t.Cleanup(client.CloseIdleConnections)
	return New(api.Connection{URL: web.URL, HTTP: client})
}

// A compatible server may say no more than the names. That it says nothing is
// another answer than no.
func TestModelsOfFewWords(t *testing.T) {
	for capabilities, want := range map[string]string{
		``:                             `null|null`,
		`null`:                         `null|null`,
		`{}`:                           `null|null`,
		`["thinking","effort"]`:        `null|null`,
		`{"thinking":true,"effort":1}`: `null|null`,
		`{"thinking":{"types":["adaptive"]},"effort":null}`:                                            `null|null`,
		`{"thinking":{"supported":true},"effort":{"supported":true}}`:                                  `null|null`,
		`{"thinking":{"supported":false},"effort":{"supported":false}}`:                                `false|[]`,
		`{"thinking":{"types":{"adaptive":{}}},"effort":{"low":{}}}`:                                   `null|null`,
		`{"thinking":{"types":{"adaptive":{"supported":false}}},"effort":{}}`:                          `false|null`,
		`{"thinking":{"supported":true,"types":{"adaptive":{"supported":true}}}}`:                      `true|null`,
		`{"effort":{"supported":true,"low":{"supported":false},"max":{"supported":null}}}`:             `null|[]`,
		`{"effort":{"supported":true,"ultra":{"supported":true},"low":{"supported":true},"max":null}}`: `null|["low","ultra"]`,
		`{"thinking":{"supported":"yes"},"effort":{"supported":"yes"}}`:                                `null|null`,
		`{"thinking":{"supported":0,"types":{"adaptive":{"supported":"true"}}}}`:                       `null|null`,
		`{"effort":{"supported":1,"low":{"supported":"true"},"max":{"supported":true}}}`:               `null|["max"]`,
		`{"effort":["low"],"thinking":{"types":{"adaptive":{"supported":true}}}}`:                      `true|null`,
	} {
		if capabilities != "" {
			capabilities = `,"capabilities":` + capabilities
		}
		models, err := connectTo(t, `{"data":[{"id":"loaf"`+capabilities+`},{"id":"bun","max_tokens":null}]}`).Models(t.Context())
		if err != nil || len(models) != 2 || models[0].ID != "loaf" || !reflect.DeepEqual(models[1], api.Model{ID: "bun", Name: "bun"}) {
			t.Fatalf("%s gave %+v, %v", capabilities, models, err)
		}
		adaptive, _ := json.Marshal(models[0].Adaptive)
		efforts, _ := json.Marshal(models[0].Efforts)
		if got := string(adaptive) + "|" + string(efforts); got != want {
			t.Errorf("%s\ngot  %s\nwant %s", capabilities, got, want)
		}
	}
	if models, err := connectTo(t, `{"data":[],"has_more":true}`).Models(t.Context()); err != nil || models != nil {
		t.Errorf("of an empty list came %+v, %v", models, err)
	}
	for page, want := range map[string]string{
		`<title>Sign in</title>`: "Sign in",
		`{"type":"error","error":{"type":"api_error","message":"The oven is cold"}}`: "The oven is cold",
		`{"data":null}`: `{"data":null}`,
	} {
		_, err := connectTo(t, page).Models(t.Context())
		if e, ok := errors.AsType[*api.Error](err); !ok || e.Message != want {
			t.Errorf("%s gave %v", page, err)
		}
	}
}
