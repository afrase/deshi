package deshi

import (
	"encoding/json"
	"testing"
)

func TestSignature(t *testing.T) {
	for schema, want := range map[string]string{
		``:                  "bake()",
		`{`:                 "bake()",
		`{"type":"object"}`: "bake()",
		`{"properties":{"z":{"type":"string"},"a":{"type":"integer"}},"required":["a"]}`:           "bake(z?, a: integer)",
		`{"properties":{"a":{"type":["null","string"]},"b":{"type":["string","number"]}}}`:         "bake(a?, b?: any)",
		`{"properties":{"a":{"anyOf":[{"type":"boolean"},{"type":"null"}]},"b":{"oneOf":[{}]}}}`:   "bake(a?: boolean, b?: any)",
		`{"properties":{"a":{"type":"array","items":{"type":"string"}},"b":{"type":"array"}}}`:     "bake(a?: string[], b?: any[])",
		`{"properties":{"a":{"type":"object","properties":{"b":{"type":"string"}}},"c":true}}`:     "bake(a?: object, c?: any)",
		`{"properties":{"a\nb":{"type":"in\nteger"}},"required":"a"}`:                              "bake(a b?: in teger)",
		`{"properties":{"a":{"type":"array","items":{"type":"array","items":{"type":"object"}}}}}`: "bake(a?: object[][])",
	} {
		if got := signature(Tool{Name: "bake", Schema: json.RawMessage(schema)}); got != want {
			t.Errorf("%s\ngot  %s\nwant %s", schema, got, want)
		}
	}
}

func TestTakesNothing(t *testing.T) {
	for schema, want := range map[string]bool{
		``: true, `{"type":"object","properties":{}}`: true, `{"additionalProperties":false}`: true,
		`{"additionalProperties":true}`: false, `{"additionalProperties":{"type":"string"}}`: false, `{"properties":{"a":{}}}`: false,
	} {
		if got := takesNothing(json.RawMessage(schema)); got != want {
			t.Errorf("%s: got %v", schema, got)
		}
	}
}

func TestStart(t *testing.T) {
	for most, want := range map[int]string{9: "é rye é", 8: "é ry...", 4: "...", 5: "é...", 3: "", 0: "", -1: ""} {
		if got := start("é rye é", most); got != want {
			t.Errorf("%d bytes are %q, not %q", most, got, want)
		}
	}
}
