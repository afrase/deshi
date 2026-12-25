package deshi

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
)

var christmas = time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

func TestTheDefaultPrompt(t *testing.T) {
	system := map[string]string{"darwin": "macOS", "linux": "Linux"}[runtime.GOOS]
	first := fmt.Sprintf(
		"You are a coding agent working with a user in /src/bakery, on %s (%s). This chat began on 2026-12-25.\n\nYou work", system, runtime.GOARCH,
	)
	for name, c := range map[string]Config{"none": {}, "the default, given back": {Prompt: DefaultPrompt}} {
		got := c.systemText("/src/bakery", christmas)
		if !strings.HasPrefix(got, first) || strings.ContainsAny(got, "{}") {
			t.Errorf("%s: %.200s", name, got)
		}
	}
}

// All places are filled at once, and only those.
func TestAnotherPrompt(t *testing.T) {
	text := func(s string) func() string { return func() string { return s } }
	for name, c := range map[string]struct {
		config       Config
		folder, want string
	}{
		"the places":       {Config{Prompt: text("Bake in {folder} on {date}. Again: {folder}")}, "/oven", "Bake in /oven on 2026-12-25. Again: /oven"},
		"a folder's name":  {Config{Prompt: text("{folder} {date}")}, "/{date}/{system}", "/{date}/{system} 2026-12-25"},
		"other braces":     {Config{Prompt: text(`{"loaf": {date }} {Folder}`)}, "/oven", `{"loaf": {date }} {Folder}`},
		"the host's words": {Config{Prompt: text("Bake."), System: text("In {folder}.")}, "/oven", "Bake.\n\nIn {folder}."},
		"none":             {Config{Prompt: text("")}, "/oven", ""},
		"only the host's":  {Config{Prompt: text(""), System: text("Bake.")}, "/oven", "Bake."},
	} {
		if got := c.config.systemText(c.folder, christmas); got != c.want {
			t.Errorf("%s: got %q", name, got)
		}
	}
}

// A chat keeps the prompt it began with, whatever the user makes of it later, and
// so do its forks and what is left of it after a compaction.
func TestAChatKeepsItsPrompt(t *testing.T) {
	prompt := "Bake in {folder}."
	b := newBakery(t, func(c *Config) { c.Prompt = func() string { return prompt } })
	yes := fake.Reply{fake.Text("Yes.")}
	b.server.Add(yes, yes, yes, yes, yes)
	c := b.create()
	c.asks("Bake")
	prompt = "Water the garden."
	c.compact("", false)
	c.ends(2)
	c.asks("Bake")
	fork := c.fork(0, "")
	fork.asks("Bake")
	want := `"system":"Bake in ` + b.folder + `."`
	for i, r := range b.posts() {
		if !strings.Contains(string(r.Body), want) {
			t.Errorf("request %d is %s", i+1, r.Body)
		}
	}
	data, err := os.ReadFile(filepath.Join(b.create().dir, "log.jsonl"))
	b.must(err)
	if !strings.Contains(string(data), prompt) {
		t.Errorf("a new chat has %s", data)
	}
	if records := readLog(t, fork.dir); records[0].Body.(log.Session).System != "Bake in "+b.folder+"." {
		t.Errorf("the fork has %+v", records[0].Body)
	}
}
