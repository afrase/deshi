package deshi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/afrase/deshi"
	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/testhome"
)

func TestMain(m *testing.M) {
	fake.KeysInMemory(m)
	remove := testhome.Use()
	defer remove()
	m.Run()
}

// Go doc shows only the aliases. Embedders can also call these methods.
var (
	_ json.Marshaler                     = deshi.Event{}
	_ json.Marshaler                     = deshi.Output{}
	_ interface{ Totals() deshi.Totals } = deshi.RequestSpend{}
	_ interface{ Address() string }      = deshi.Connection{}
	_ interface {
		Entry() json.RawMessage
		Variables() []string
		Fill([]string) (deshi.MCPServer, error)
		FillURL([]string) (deshi.MCPServer, error)
		Runs(deshi.MCPServer) bool
		SignsIn() bool
		Secrets() []string
	} = deshi.MCPServer{}
	_ interface {
		ForUser() bool
		ForModel() bool
	} = deshi.Skill{}
)

func TestConfigurationAsAnEmbedder(t *testing.T) {
	h, err := deshi.New(deshi.Config{Home: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := h.Close(t.Context()); err != nil {
			t.Error(err)
		}
	}()
	c := deshi.Connection{
		Name: "bakery", API: deshi.APIChat, BaseURL: "https://oven.example/", Reasoning: "thoughts",
		Limits: map[string]deshi.Limits{"loaf": {Window: 8000}},
		Models: map[string]deshi.Said{"loaf": {API: deshi.APIChat}},
	}
	if err := h.SaveConnection(c); err != nil {
		t.Fatal(err)
	}
	all, err := h.Connections()
	if err != nil || len(all) != 1 {
		t.Fatalf("got %d connections, %v", len(all), err)
	}
	got := all[0]
	if got.Address() != "https://oven.example" || got.Reasoning != c.Reasoning ||
		got.Limits["loaf"] != c.Limits["loaf"] || got.Models["loaf"].API != deshi.APIChat {
		t.Error("the connection changed on disk")
	}

	const entry = `{"command":"oven","args":["${FLOUR}"],"extra":{"z":1.50,"a":"<rye>"}}`
	if err := h.SaveMCPEntry("shop", json.RawMessage(entry)); err != nil {
		t.Fatal(err)
	}
	states, err := h.MCPServers("")
	if err != nil || len(states) != 1 {
		t.Fatalf("got %d servers, %v", len(states), err)
	}
	server := states[0].Server
	var raw bytes.Buffer
	if err := json.Compact(&raw, server.Entry()); err != nil {
		t.Fatal(err)
	}
	if server.Kind != deshi.MCPLocal || raw.String() != entry || !slices.Equal(server.Variables(), []string{"FLOUR"}) {
		t.Error("the server entry or its variables changed on disk")
	}
}

func TestSessionAsAnEmbedder(t *testing.T) {
	model := fake.New(
		fake.Reply{fake.Call{Tool: "mcp", Arguments: `{"server":"shelf","tool":"count","arguments":{"kind":"rye"}}`}},
		fake.Reply{fake.Text("Twelve.")},
	)
	web := httptest.NewServer(model)
	defer web.Close()
	h, err := deshi.New(deshi.Config{
		Home: t.TempDir(),
		Env:  func(string) []string { return []string{"FLOUR=rye"} },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := h.Close(t.Context()); err != nil {
			t.Error(err)
		}
	}()
	conn := deshi.Connection{Name: "bakery", API: deshi.APIMessages, BaseURL: web.URL, KeyEnv: "FLOUR"}
	if err := h.SaveConnection(conn); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	options := deshi.Options{Connection: conn.Name, Model: "loaf"}
	chat, err := h.Create(ctx, t.TempDir(), options)
	if err != nil {
		t.Fatal(err)
	}
	chat.Serve(shelf{"rye": "12"})
	prompt := deshi.Prompt{ID: "p1", Text: "How much rye is left?"}
	if err := chat.Send(ctx, prompt); err != nil {
		t.Fatal(err)
	}
	var input int64
	var result, reply string
	var written []string
turn:
	for event, err := range chat.Events(ctx, 0) {
		if err != nil {
			t.Fatal(err)
		}
		switch body := event.Body.(type) {
		case deshi.Input:
			if body.ID == prompt.ID {
				input = event.N
			}
		case deshi.CommandResult:
			result, written = body.Text, body.Written
		case deshi.Reply:
			reply = body.Text
		case deshi.TurnEnded:
			if body.How != "done" {
				t.Fatalf("turn %s: %v", body.How, body.Error)
			}
			break turn
		}
	}
	if input == 0 || !strings.HasPrefix(result, "12\n") || !slices.Equal(written, []string{"12"}) || reply != "Twelve." {
		t.Fatalf("input %d, tool result %q, written %q, reply %q", input, result, written, reply)
	}
	if v := model.Violations(); len(v) != 0 {
		t.Error(v)
	}
	if _, account, err := chat.Snapshot(ctx); err != nil || account.Total.Requests != 2 {
		t.Errorf("snapshot: %d requests, %v", account.Total.Requests, err)
	}
	fork, err := chat.Fork(ctx, 0, "")
	if err != nil || fork.Options() != options || fork.Info().From != chat.Info().ID {
		t.Fatalf("fork didn't inherit the chat: %v", err)
	}
	if bad, err := chat.Fork(ctx, -1, ""); bad != nil || !errors.Is(err, deshi.ErrPoint) {
		t.Errorf("invalid fork: %v, %v", bad, err)
	}
	if got, err := chat.Rewind(ctx, input); err != nil || got.ID != prompt.ID || got.Text != prompt.Text {
		t.Errorf("rewind: %+v, %v", got, err)
	}
}

func TestCompletionAsAnEmbedder(t *testing.T) {
	model := fake.New(fake.Reply{fake.Text("Rye")}, fake.Reply{fake.Text("Oat")})
	web := httptest.NewServer(model)
	defer web.Close()
	h, err := deshi.New(deshi.Config{Home: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := h.Close(t.Context()); err != nil {
			t.Error(err)
		}
	}()
	if err := h.SaveConnection(deshi.Connection{Name: "bakery", API: deshi.APIMessages, BaseURL: web.URL}); err != nil {
		t.Fatal(err)
	}
	if err := h.SetKey("bakery", []byte("warm-key")); err != nil {
		t.Fatal(err)
	}
	first, err := h.Complete(t.Context(), "bakery", "loaf", "Name it", "A dark loaf")
	if err != nil || first.Text != "Rye" {
		t.Errorf("got %+v, %v", first, err)
	}
	second, err := h.CompleteWithTitle(t.Context(), "bakery", "loaf", "Name it", "A dark loaf", "Bakery")
	if err != nil || second.Text != "Oat" {
		t.Errorf("got %+v, %v", second, err)
	}
	sent := model.Requests()
	if len(sent) != 2 || sent[0].Header.Get("X-Title") != "Deshi" || sent[1].Header.Get("X-Title") != "Bakery" {
		t.Fatalf("the wrong titles in %d requests", len(sent))
	}
	if !bytes.Equal(sent[0].Body, sent[1].Body) {
		t.Error("the title changed the body")
	}
}
