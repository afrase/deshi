package messages

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// A chat that the first version of the format began goes on, and what it sent
// then it sends to the byte today: to the two models it has asked, and to one
// that gets all of it in plain form.
func TestAChatOfTheFirstVersion(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "v1", "log.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "log.jsonl"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	l, records, err := log.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close() //nolint:errcheck // the test is over
	if err := l.ReadOnly(); err != nil {
		t.Fatal(err)
	}
	for _, model := range []string{"baker-1", "gardener-1", "miller-1"} {
		picked, err := l.Append(log.Options{API: "messages", URL: "https://oven.example", Model: model})
		if err != nil {
			t.Fatal(err)
		}
		records = append(records, picked)
		chat, err := view.Build(records)
		if err != nil {
			t.Fatal(err)
		}
		got, err := New(api.Connection{}).Build(api.Request{Chat: chat, Model: model, Image: loadImage})
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Join("testdata", "v1", model+".json")
		want, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(append(got, '\n'), want) {
			t.Errorf("%s:\ngot  %s\nwant %s", model, got, want)
		}
	}
}
