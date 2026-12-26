package orderedjson

import (
	"encoding/json"
	"testing"
)

// What isn't known here keeps its place and its bytes.
func TestObjectKeepsWhatItWasGiven(t *testing.T) {
	const loaf = `{"z":1e2,"a":"\u00e9<\/b>","n":{"y":null,"x":[1, 2]}}`
	o, err := ParseObject([]byte(loaf))
	if err != nil {
		t.Fatal(err)
	}
	o = o.With("a", json.RawMessage(`"b"`)).With("new", json.RawMessage(`true`))
	got, err := Encode(o)
	if want := `{"z":1e2,"a":"b","n":{"y":null,"x":[1,2]},"new":true}`; err != nil || string(got) != want {
		t.Errorf("got  %s, %v\nwant %s", got, err, want)
	}
	if got := string(o.Get("z")); got != "1e2" {
		t.Errorf("got %q", got)
	}
}

func TestDuplicateFieldsKeepTheFirstPlaceAndLastValue(t *testing.T) {
	o, err := ParseObject([]byte(`{"<b>":0,"a":"<&>","\u003cb>":1.50}`))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Encode(o)
	if want := `{"<b>":1.50,"a":"<&>"}`; err != nil || string(got) != want {
		t.Errorf("got %s, %v, want %s", got, err, want)
	}
}
