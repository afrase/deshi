package deshi_test

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"

	"github.com/afrase/deshi"
)

// Go doc shows only the aliases. Embedders can also call these methods.
var (
	_ interface{ Address() string } = deshi.Connection{}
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
