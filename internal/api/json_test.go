package api

import (
	"encoding/json"
	"testing"
)

func TestMerge(t *testing.T) {
	const bread = `{"flour":"rye","oven":{"heat":230,"steam":true},"steps":["mix","rest"]}`
	for _, c := range []struct{ patch, want string }{
		{`{}`, bread},
		{`{"steps":null}`, `{"flour":"rye","oven":{"heat":230,"steam":true}}`},
		{`{"salt":null}`, bread},
		{`{"flour":"oat"}`, `{"flour":"oat","oven":{"heat":230,"steam":true},"steps":["mix","rest"]}`},
		{`{"oven": {"steam": null, "fan": false}}`, `{"flour":"rye","oven":{"heat":230,"fan":false},"steps":["mix","rest"]}`},
		{`{"flour":{"kind":"rye","old":null}}`, `{"flour":{"kind":"rye"},"oven":{"heat":230,"steam":true},"steps":["mix","rest"]}`},
		{`{"steps":["bake"],"z":"<b>","a":1.50}`, `{"flour":"rye","oven":{"heat":230,"steam":true},"steps":["bake"],"z":"<b>","a":1.50}`},
	} {
		got, err := Merge(json.RawMessage(bread), json.RawMessage(c.patch))
		if err != nil || string(got) != c.want {
			t.Errorf("%s\ngot  %s, %v\nwant %s", c.patch, got, err, c.want)
		}
	}
	for _, bad := range []string{``, `null`, `[]`, `{"a":1`, `{"a":1} x`} {
		if got, err := Merge(json.RawMessage(bread), json.RawMessage(bad)); err == nil {
			t.Errorf("%q was taken: %s", bad, got)
		}
	}
}
