package attempt

import (
	"strings"
	"testing"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// What is left out after each refusal of a model that may take no field
// either, one after the other. P are the new pictures, T the thinking and E the
// effort.
func TestPicturesAndFields(t *testing.T) {
	const limit = 10_000
	unsure := log.Options{Model: "bakery/image-loaf", Adaptive: true, Unsure: true, Effort: "high", Window: limit}
	type said struct {
		words  string
		tokens int64
	}
	says := func(words ...string) []said {
		var all []said
		for _, w := range words {
			all = append(all, said{w, 1})
		}
		return all
	}
	for name, c := range map[string]struct {
		said []said
		want string // what is still sent after each, and no where nothing could be left out
	}{
		"images":              {says("an Image_url is unknown", "what?"), "TE, E"},
		"the model's name":    {says("image-loaf: effort is unknown"), "PT"},
		"a field is named":    {says("thinking is unknown", "images are too", "what?"), "PE, E, -"},
		"nothing is named":    {says("what?", "what?", "what?", "what?"), "TE, PE, P, PTE no"},
		"a field after that":  {says("what?", "effort is unknown", "what?"), "TE, PT, P"},
		"images after that":   {says("what?", "no image", "what?"), "TE, E, -"},
		"too big":             {[]said{{"what?", limit + 1}}, "PTE no, too big"},
		"too big, and images": {[]said{{"no image", limit + 1}, {"no image", limit + 1}}, "TE, TE no, too big"},
	} {
		records := view.With(nil, log.Session{}, unsure, log.Input{Text: "Bake"}, log.Reply{Calls: []log.Call{{Call: "c1"}}},
			log.Result{Call: "c1", Images: []log.Image{{File: "img/a.png"}}}, unsure)
		a := New(unsure)
		var got []string
		for _, s := range c.said {
			failure := &log.Error{Status: 400, Kind: string(api.Refused), Message: s.words}
			ok := a.leaveOut(records, nil, failure, 7, s.tokens)
			sent := ""
			if len(a.pictures(records, nil)) > 0 {
				sent += "P"
			}
			if a.Options.Adaptive {
				sent += "T"
			}
			if a.Options.Effort != "" {
				sent += "E"
			}
			if sent == "" {
				sent = "-"
			}
			if !ok {
				sent += " no"
			}
			if failure.Kind == string(api.TooBig) {
				sent += ", too big"
			}
			got = append(got, sent)
		}
		if got := strings.Join(got, ", "); got != c.want {
			t.Errorf("%s: got %s, want %s", name, got, c.want)
		}
	}
}
