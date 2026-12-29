package catalog

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/afrase/deshi/internal/connect"
)

// sample is a small public list. The garden makes the models rye and oat, the mill
// makes corn, the field makes spud with its own name in front, and the others only
// serve them. Each has a window of its own, by which a test knows whose entry it got.
const sample = `{
	"garden": {"id": "garden", "npm": "@ai-sdk/openai", "models": {
		"rye-5.6":  {"reasoning": true, "reasoning_options": [{"type": "effort", "values": ["low", "high", "max"]}], "limit": {"context": 101000, "output": 8000}, "canonical_model_id": "garden/rye-5.6"},
		"rye-mini": {"reasoning": false, "limit": {"context": 102000, "output": 8000}},
		"oat":      {"reasoning": true, "reasoning_options": [{"type": "toggle"}, {"type": "budget_tokens"}], "limit": {"context": 103000, "output": 8000}},
		"spelt":    {"reasoning": true, "limit": {"context": 104000, "output": 8000}}
	}},
	"mill": {"id": "mill", "npm": "@ai-sdk/anthropic", "api": "https://api.mill.example/v1", "models": {
		"Corn-2":   {"reasoning": true, "reasoning_options": [{"type": "effort", "values": ["low", "high", "low", 7, "Not a word", "default"]}], "limit": {"context": 201000, "output": 8000}},
		"spelt":    {"reasoning": true, "limit": {"context": 204000, "output": 8000}}
	}},
	"meadow": {"id": "meadow", "npm": "@ai-sdk/openai-compatible", "api": "https://gate.meadow.example/v1", "models": {
		"garden/rye-5-6":  {"reasoning": true, "reasoning_options": [{"type": "effort", "values": ["low"]}], "limit": {"context": 301000, "output": 8000}, "canonical_model_id": "garden/rye-5.6"},
		"mill-org/corn-2": {"limit": {"context": 302000}, "canonical_model_id": "mill/corn-2"},
		"garden/oat":      {"limit": {"context": 303000}},
		"meadow/oat-fast": {"limit": {"context": 304000}, "canonical_model_id": "garden/oat"},
		"garden/spelt":    {"limit": {"context": 305000}},
		"mill/spelt":      {"limit": {"context": 306000}},
		"field/auto":      {"limit": {"context": 310000}},
		"shed/oat-prime":  {"limit": {"context": 311000}},
		"garden/gone":     {"limit": {"context": 307000}, "canonical_model_id": "garden/gone"},
		"native":          {"limit": {"context": 308000}, "provider": {"npm": "@ai-sdk/anthropic"}},
		"shaped":          {"limit": {"context": 309000}, "provider": {"shape": "responses"}}
	}},
	"field": {"id": "field", "models": {
		"field/Spud-2": {"limit": {"context": 601000}, "canonical_model_id": "field/spud-2"},
		"field/auto":   {"limit": {"context": 602000}}
	}},
	"shed": {"id": "shed", "api": "http://127.0.0.1:8080/v1", "models": {
		"shed/rye-5.6": {"limit": {"context": 401000}},
		"rye-5.6":      {"limit": {"context": 402000}},
		"gone":         {"limit": {"context": 403000}},
		"loaf":         {"limit": {"context": 404000}},
		"oat-prime":    {"limit": {"context": 406000}, "canonical_model_id": "garden/oat"},
		"shed/gone":    {"limit": {"context": 405000}}
	}},
	"plan-a": {"api": "https://plans.example/a/v1", "npm": "x", "models": {"bun": {"limit": {"context": 501000}}, "roll": {"limit": {"context": 503000}}}},
	"plan-b": {"api": "https://plans.example/b/v1", "npm": "x", "models": {"bun": {"limit": {"context": 502000}}, "roll": {"limit": {"context": 503000}}}}
}`

func sampleList(t *testing.T) *List {
	t.Helper()
	providers, err := reduce([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	return newList(providers)
}

func TestWhoseEntryItIs(t *testing.T) {
	const gate = "https://gate.example/v1"
	l := sampleList(t)
	for _, c := range []struct {
		address, id string
		window      int64
	}{
		// The provider at the address comes first.
		{"https://gate.meadow.example/v1", "garden/rye-5-6", 301000},
		{"https://GATE.meadow.example:443", "garden/rye-5.6", 301000},
		{"https://gate.meadow.example/v1", "rye-5.6", 101000}, // it doesn't list that one so
		{"http://127.0.0.1:8080/v1", "loaf", 0},               // that may be anybody's
		{"https://plans.example/a/v1", "bun", 501000},
		{"https://plans.example/b", "bun", 502000},
		{"https://plans.example", "bun", 0},
		{"https://plans.example", "roll", 503000}, // both say the same

		// Then the maker that stands in the id.
		{gate, "garden/rye-5.6", 101000},
		{gate, "Garden/RYE-5-6", 101000},
		{gate, "far/off/garden/rye-5.6", 101000},
		{gate, "shed/rye-5.6", 402000},
		{gate, "mill/corn-2", 201000},
		{gate, "field/Spud-2", 601000}, // who has the name in front of its own ids too
		{gate, "field/spud.2", 601000},
		{gate, "nobody/rye-5.6", 0},
		{gate, "garden/rye-5.6-20260901", 0},

		// Then the one that the list names.
		{gate, "rye-5.6", 101000}, // although another has it with its own name in front
		{gate, "rye-5-6", 101000},
		{gate, "mill-org/Corn-2", 201000},
		{gate, "corn-2", 201000},
		{gate, "oat", 103000},
		{gate, "oat-fast", 0},
		{gate, "oat-prime", 0}, // who has that made it from another's
		{gate, "shed/oat-prime", 406000},
		{gate, "spelt", 0}, // two make one of that name
		{gate, "gone", 0},  // its maker has it no longer, and who else has it isn't its maker
		{gate, "spud-2", 601000},
		{gate, "auto", 0}, // that may be anything here
		{gate, "loaf", 0},
		{gate, "rye", 0},
		{gate, "", 0},
		{"", "rye-5.6", 101000},
		{"%", "rye-5.6", 101000},
	} {
		if got := l.At(c.address)(c.id); got.Limits.Window != c.window {
			t.Errorf("%s at %s: got the window %d, not %d", c.id, c.address, got.Limits.Window, c.window)
		}
	}
}

func TestWhatAnEntrySays(t *testing.T) {
	at := sampleList(t).At("https://gate.meadow.example/v1")
	for id, want := range map[string]connect.Public{
		"rye-5.6":         {API: connect.Responses, Efforts: []string{"low", "high", "max"}, Limits: connect.Limits{Window: 101000, Output: 8000}},
		"garden/rye-mini": {API: connect.Responses, Efforts: []string{}, Limits: connect.Limits{Window: 102000, Output: 8000}},
		"garden/oat":      {API: connect.Chat, Limits: connect.Limits{Window: 303000}},
		"oat":             {API: connect.Responses, Limits: connect.Limits{Window: 103000, Output: 8000}},
		"corn-2":          {API: connect.Messages, Efforts: []string{"low", "high"}, Limits: connect.Limits{Window: 201000, Output: 8000}},
		"native":          {API: connect.Messages, Limits: connect.Limits{Window: 308000}},
		"shaped":          {API: connect.Responses, Limits: connect.Limits{Window: 309000}},
		"shed/loaf":       {Limits: connect.Limits{Window: 404000}}, // no package is named
		"somebody/other":  {},
	} {
		if got := at(id); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v, not %+v", id, got, want)
		}
	}
}

func TestTheSizes(t *testing.T) {
	for limit, want := range map[string]connect.Limits{
		`{"context": 1050000, "input": 922000, "output": 128000}`: {Window: 922000, Output: 128000},
		`{"context": 200000, "input": 200000, "output": 64000}`:   {Window: 200000, Output: 64000},
		`{"input": 50000}`: {Window: 50000},
		`{"context": 100000, "input": 0, "output": 0}`:    {Window: 100000},
		`{"context": 4000, "output": 10}`:                 {},
		`{"context": -200000, "output": 1e300}`:           {},
		`{"context": "200000", "output": [1]}`:            {},
		`{"context": true, "input": {}, "output": 32000}`: {Output: 32000},
		`[]`:   {},
		`null`: {},
	} {
		providers, err := reduce([]byte(`{"mill": {"models": {"corn": {"limit": ` + limit + `}}}}`))
		if err != nil {
			t.Fatal(err)
		}
		if got := providers["mill"].Models["corn"].public().Limits; got != want {
			t.Errorf("%s: got %+v, not %+v", limit, got, want)
		}
	}
}

// Most take low, half take max and high, and few take the others.
func TestWhatMostModelsTake(t *testing.T) {
	models := func(efforts ...[]string) map[string]savedProvider {
		all := map[string]entry{"oat": {}, "rye": {Efforts: []string{}}} // they don't count
		for i, e := range efforts {
			all[string(rune('a'+i))] = entry{Efforts: e}
		}
		return map[string]savedProvider{"mill": {Models: all}}
	}
	if got := usual(models([]string{"max", "low"}, []string{"low", "high", "odd"}, []string{"low", "high"}, []string{"none", "max"})); !slices.Equal(got, []string{"low", "high", "max"}) {
		t.Errorf("got %q", got)
	}
	if got := usual(models()); len(got) != 0 {
		t.Errorf("of none it is %q", got)
	}
}

// A list without an end would take up far more memory than its size.
func TestAListOfTooManyModels(t *testing.T) {
	two := func(n int) string { // providers with n models each
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, `,"%d":{}`, i)
		}
		return `{"mill": {"models": {` + b.String()[1:] + `}}, "shed": {"models": {` + b.String()[1:] + `}}}`
	}
	if got, err := reduce([]byte(two(maxModels / 2))); err != nil || len(got) != 2 {
		t.Errorf("got %d providers, %v", len(got), err)
	}
	if _, err := reduce([]byte(two(maxModels/2 + 1))); err == nil {
		t.Error("it was taken")
	}
}

// Whatever stands in the list, the good entries beside it are taken.
func TestJunkInTheList(t *testing.T) {
	providers, err := reduce([]byte(`{
		"a": null, "b": 7, "c": [], "d": "x", "e": {"models": []}, "f": {"models": {"x": 3, "y": "z", "w": []}}, "": {"models": {"x": {}}},
		"mill": {"api": 7, "npm": [], "models": {
			"odd": {"reasoning": "yes", "reasoning_options": {"type": "effort"}, "limit": 3, "canonical_model_id": 4, "provider": "x"},
			"corn": {"reasoning": true, "reasoning_options": [3, null, {"type": 4}, {"type": "effort", "values": "low"}, {"type": "effort", "values": [null, {}, "high", "a b", "\u001b[2J", "waytoolongtobeawordforaneffort"]}], "limit": {"context": 90000}, "canonical_model_id": "/x"}
		}}
	}`))
	want := map[string]savedProvider{"mill": {Models: map[string]entry{
		"odd":  {},
		"corn": {Efforts: []string{"high"}, Window: 90000},
	}}}
	if err != nil || !reflect.DeepEqual(providers, want) {
		t.Errorf("got %+v, %v", providers, err)
	}
	newList(providers).At("https://mill.example")("mill/corn")
	for _, text := range []string{"", "[]", "<html>", `{"mill": {}}`, "{}", "null", `{"mill": {"models": {"corn": {}}}`} {
		if got, err := reduce([]byte(text)); err == nil {
			t.Errorf("%q: got %+v", text, got)
		}
	}
}

func TestAPIRatesByModel(t *testing.T) {
	providers, err := reduce([]byte(`{
		"mill": {"models": {
			"oat": {"cost": {"input": 1}}, "rye": {"cost": {"input": 2}},
			"bun": {"cost": {"input": 3}}, "roll": {"cost": {"input": 4}},
			"corn": {"cost": {"input": 5}}, "cake": {"cost": {"input": 6}}
		}},
		"club": {"models": {
			"rye": {"canonical_model_id": "mill/rye", "cost": {"input": 0}},
			"bun": {"cost": {"input": 8}}, "roll": {},
			"corn": {"cost": {"input": 9}}, "mill/corn": {},
			"new": {"canonical_model_id": "mill/oat", "cost": {"input": 0}},
			"lost": {"canonical_model_id": "gone/lost", "cost": {"input": 0}},
			"mill/cake": {"canonical_model_id": "mill/cake"},
			"shed/cake": {"canonical_model_id": "shed/cake"}
		}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	l := newList(providers)
	if l.At("")("oat").Prices != nil {
		t.Error("the pricing fallback also chose a provider for capabilities")
	}
	for id, want := range map[string]float64{
		"oat": 1, "rye": 2, "club/rye": 2, "mill/bun": 3, "club/bun": 8, "corn": 5,
	} {
		if p := l.Prices(id); p == nil || p.Input == nil || *p.Input != want {
			t.Errorf("%s: got %+v, want input %v", id, p, want)
		}
	}
	for _, id := range []string{"bun", "roll", "cake", "new", "lost", "/rye"} {
		if p := l.Prices(id); p != nil {
			t.Errorf("%s: guessed %+v", id, p)
		}
	}
}
