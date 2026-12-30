package notes

import (
	"encoding/json"
	"testing"
)

func TestTakesNothing(t *testing.T) {
	for schema, want := range map[string]bool{
		``: true, `{"type":"object","properties":{}}`: true, `{"additionalProperties":false}`: true,
		`{"additionalProperties":true}`: false, `{"additionalProperties":{"type":"string"}}`: false, `{"properties":{"a":{}}}`: false,
	} {
		if got := TakesNothing(json.RawMessage(schema)); got != want {
			t.Errorf("%s: got %v", schema, got)
		}
	}
}

func TestStart(t *testing.T) {
	for most, want := range map[int]string{9: "é rye é", 8: "é ry...", 4: "...", 5: "é...", 3: "", 0: "", -1: ""} {
		if got := Start("é rye é", most); got != want {
			t.Errorf("%d bytes are %q, not %q", most, got, want)
		}
	}
}
