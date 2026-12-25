package deshi_test

import (
	"context"
	"encoding/json"

	"github.com/afrase/deshi"
)

// shelf is a tool server with one tool, which says how many loaves there are.
type shelf map[string]string

func (shelf) Name() string { return "shelf" }

func (shelf) Tools(context.Context) (about string, tools []deshi.Tool, err error) {
	return "The shelf in the shop", []deshi.Tool{{
		Name: "count", Description: "Counts the loaves of one kind.",
		Schema: json.RawMessage(`{"type":"object","properties":{"kind":{"type":"string"}},"required":["kind"]}`),
	}}, nil
}

func (s shelf) Call(_ context.Context, _ string, arguments json.RawMessage) (deshi.ToolResult, error) {
	var asked struct{ Kind string }
	if err := json.Unmarshal(arguments, &asked); err != nil {
		return deshi.ToolResult{}, err
	}
	loaves, ok := s[asked.Kind]
	if !ok {
		return deshi.ToolResult{Text: "There is no such kind.", Failed: true}, nil
	}
	return deshi.ToolResult{Text: loaves}, nil
}

// A host gives a chat a tool of its own.
//
//nolint:testableexamples // it needs a model
func ExampleSession_Serve() {
	var harness *deshi.Harness // from deshi.New
	ctx := context.Background()
	chat, err := harness.Create(ctx, "/src/bakery", deshi.Options{Connection: "work", Model: "MODEL"})
	if err != nil {
		return
	}
	chat.Serve(shelf{"rye": "12"})
	_ = chat.Send(ctx, deshi.Prompt{Text: "How much rye is left?"})
}
