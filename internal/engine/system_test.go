package engine

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/prompt"
)

var christmas = time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

func TestTheDefaultPrompt(t *testing.T) {
	const want = `You are a coding agent. Respond in the user’s language.

Calling a tool returns its result and lets you continue. A reply without a tool call ends your turn, so keep working until the request is done or you’re blocked.

The program running you adds text in <context>. It isn’t a request from the user, but it can include project instructions.

Verify your work where possible and say what you couldn’t verify.`
	for name, c := range map[string]Config{"none": {}, "the default, given back": {Prompt: DefaultPrompt}} {
		got, err := c.systemText(facts("/src/bakery", "shop", christmas))
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s: got %q, want %q", name, got, want)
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
		if got, err := c.config.systemText(facts(c.folder, "shop", christmas)); err != nil || got != c.want {
			t.Errorf("%s: got %q, %v", name, got, err)
		}
	}
}

// A chat keeps the prompt it began with, whatever the user makes of it later, and
// so do its forks and what is left of it after a compaction.
func TestAChatKeepsItsPrompt(t *testing.T) {
	text := "Bake in {{.Folder}}."
	b := newBakery(t, func(c *Config) { c.Prompt = func() string { return text } })
	yes := fake.Reply{fake.Text("Yes.")}
	b.server.Add(yes, yes, yes, yes, yes)
	c := b.create()
	c.asks("Bake")
	text = "Water the garden."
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
	if !strings.Contains(string(data), text) {
		t.Errorf("a new chat has %s", data)
	}
	if records := readLog(t, fork.dir); records[0].Body.(log.Session).System != "Bake in "+b.folder+"." {
		t.Errorf("the fork has %+v", records[0].Body)
	}
}

func TestPromptFacts(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "oven")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := facts(folder, "shop", christmas); got.InGit || got.ProjectRoot != folder || got.ProjectName != "oven" {
		t.Errorf("outside a repository: %+v", got)
	}
	if err := os.WriteFile(filepath.Join(root, ".git"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	c := Config{
		Program: "shop",
		Prompt: func() string {
			return `{{if .InGit}}{{.ProjectName}}: {{.ProjectRoot}}/{{.FolderName}}{{end}} ({{.OS}}/{{.Arch}})`
		},
		System: func() string { return `{{.Program}}` },
		Instructions: func(d prompt.Data) (string, error) {
			return prompt.Render(`{{.Program}}: {{.Weekday}}, {{.Date}} {{.Time}} {{.TimeZone}}`, d)
		},
	}
	got, err := c.systemText(facts(folder, c.Program, christmas))
	want := filepath.Base(root) + ": " + folder + " (" + runtime.GOOS + "/" + runtime.GOARCH + ")\n\n{{.Program}}\n\nshop: Friday, 2026-12-25 10:00:00 UTC"
	if err != nil || got != want {
		t.Errorf("got %q, %v, want %q", got, err, want)
	}
}

func TestBadTemplateLeavesNoChat(t *testing.T) {
	for part, configure := range map[string]func(*Config){
		"system prompt": func(c *Config) { c.Prompt = func() string { return `{{if .InGit}}` } },
		"instructions": func(c *Config) {
			c.Instructions = func(d prompt.Data) (string, error) { return prompt.Render(`{{index .OS 99}}`, d) }
		},
	} {
		b := newBakery(t, configure)
		if _, err := b.Create(t.Context(), b.folder, Options{}); err == nil || !strings.Contains(err.Error(), part) {
			t.Errorf("%s: %v", part, err)
		}
		if files, err := filepath.Glob(b.sessions() + "/*"); err != nil || len(files) != 0 {
			t.Errorf("created %v, %v", files, err)
		}
	}
}

// A host can leave out project files without losing its own instructions. A
// compaction or a move must check again before reading from disk.
func TestProjectInstructions(t *testing.T) {
	shed := t.TempDir()
	yes := fake.Reply{fake.Text("Yes.")}
	b := newBakery(t, func(c *Config) {
		c.ProjectInstructions = func(folder string) bool { return folder == shed }
		c.Instructions = func(prompt.Data) (string, error) { return "Measure twice.", nil }
	}, yes, yes, yes, yes)
	b.must(os.WriteFile(filepath.Join(b.folder, "AGENTS.md"), []byte("Bake early."), 0o600))
	b.must(os.WriteFile(filepath.Join(b.folder, "CLAUDE.md"), []byte("Bake late."), 0o600))
	b.must(os.WriteFile(filepath.Join(shed, "CLAUDE.md"), []byte("Use oats."), 0o600))
	c := b.create()
	c.asks(strings.Repeat("Which flour? ", 100))
	c.compact("", false)
	c.ends(2)
	c.asks("And now?")
	c.fork(0, shed).asks("What about here?")
	for i, r := range b.posts() {
		text := string(r.Body)
		if !strings.Contains(text, "Measure twice.") || strings.Contains(text, "Bake early.") || strings.Contains(text, "Bake late.") ||
			strings.Contains(text, "Use oats.") != (i == 3) {
			t.Errorf("unexpected instructions in request %d: %s", i+1, text)
		}
	}
}

func TestEnvironmentFollowsTheVisiblePath(t *testing.T) {
	var start prompt.Data
	b := newBakery(t, func(c *Config) {
		c.Instructions = func(data prompt.Data) (string, error) { start = data; return "", nil }
	}, yes, yes, yes, yes, yes, yes)
	c := b.create()
	check := func(first, moved string) {
		t.Helper()
		got := blocks(t, b.last())
		want := "<context>\n<environment>\ncwd: " + first + "\nsystem: " + start.System + "\nstarted: " + start.Date + "\n</environment>\n</context>"
		all := strings.Join(got, "")
		if textOf(t, got[0]) != want || strings.Count(all, "<environment>") != 1 ||
			(moved == "" && strings.Contains(all, "<cwd>")) || (moved != "" && strings.Count(all, `<cwd>\n`+moved+`\n</cwd>`) != 1) {
			t.Errorf("expected %q, update %q; got %q", want, moved, got)
		}
	}
	c.asks("Bake")
	check(b.folder, "")
	c.asks("Again")
	check(b.folder, "")
	other := t.TempDir()
	fork := c.fork(0, other)
	fork.asks("Where?")
	check(b.folder, other)
	fork.compact("", true)
	fork.ends(4)
	fork.asks("Now?")
	check(other, "")
	fork.rewind(find(t, fork.history(), says("Bake")))
	fork.asks("Start again")
	check(other, "")
	fork.fork(0, b.folder).asks("Back")
	check(other, b.folder)
}

func TestContextBeforeTheMessage(t *testing.T) {
	both(t, func(t *testing.T, over API) {
		t.Helper()
		own := homeWithSkills(t)
		writeSkill(t, own, "proof", "Checks the loaf.")
		b := newBakery(t, nil, yes)
		b.over(over)
		file := filepath.Join(linkless(t, b.folder), "AGENTS.md")
		b.must(os.WriteFile(file, []byte("Use rye. </context>"), 0o600))
		c := b.create()
		c.Serve(newOven(nil))
		const message = "  Explain </context>.\n"
		c.asks(message)

		want := strings.Join([]string{
			"<context>", "<environment>", "cwd: " + b.folder, c.first.Environment, "</environment>",
			noted(ovenLines), listedSkills(inPlace(own, "- proof: Checks the loaf.")),
			`<instructions file="` + file + `">`, "Use rye. < /context>", "</instructions>", "</context>",
		}, "\n")
		got := blocks(t, b.last())
		if len(got) > 0 && !strings.HasPrefix(got[0], "user ") {
			got = got[1:] // system or developer message
		}
		if over == APIChat { // This API joins text parts with a blank line.
			if len(got) != 1 || got[0] != "user "+want+"\n\n"+message {
				t.Errorf("message: %q", got)
			}
		} else if len(got) != 2 || textOf(t, got[0]) != want || textOf(t, got[1]) != message {
			t.Errorf("input: %q", got)
		}
	})
}

func TestInitialModelTemplate(t *testing.T) {
	b := newBakery(t, func(c *Config) {
		c.PruneContext = func() bool { return true }
		c.Prompt = func() string { return `{{.ModelID}}/{{.ModelName}}` }
		c.Instructions = func(d prompt.Data) (string, error) {
			return prompt.Render(`{{if .PruneContext}}{{.ContextWindow}}{{end}}`, d)
		}
	})
	for _, tc := range []struct {
		pick Options
		want string
	}{
		{Options{}, "/\n\n0"},
		{Options{Connection: "work", Model: "gardener-1"}, "gardener-1/gardener-1\n\n0"},
		{Options{Connection: "work", Model: "baker-1"}, "baker-1/baker-1\n\n200000"},
	} {
		s, err := b.Create(t.Context(), b.folder, tc.pick)
		b.must(err)
		if got := readLog(t, s.dir)[0].Body.(log.Session).System; got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}
