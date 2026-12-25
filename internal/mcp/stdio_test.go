package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"

	"github.com/afrase/deshi/internal/mcp/mcptest"
)

func TestServerThatDoesNotStart(t *testing.T) {
	quick, _ := configOf(t, program, mcptest.Script{
		Weep: "\x1b[31mError\x1b[0m: the token " + key + " is wrong\n    at Oven.bake (oven.js:3)\n", Exit: 4,
	})
	quick.Secrets = []string{key, "1"}
	missing, _ := configOf(t, program, mcptest.Script{})
	missing.Command, missing.Env = "oven", []string{"PATH=/usr/bin:/bin"}
	nowhere := missing
	nowhere.Dir += "/gone"
	for want, config := range map[string]Config{
		"it ended with exit code 4. It last wrote: Error: the token *** is wrong": quick,
		`the program "oven" was not found in the folders of PATH`:                 missing,
		"the folder " + nowhere.Dir + " is gone":                                  nowhere,
		"its address is not one of the kind https://host/path":                    {},
	} {
		c, err := Connect(t.Context(), config)
		if e := failure(t, c, err); e.Text != want || !e.NotRun {
			t.Errorf("failed: %+v, want %s", e, want)
		}
	}
}

func TestServerThatIsSlowToStart(t *testing.T) {
	set(t, &startLimit, 100*time.Millisecond)
	for _, w := range ways {
		config, _ := configOf(t, w, mcptest.Script{Mute: "initialize"})
		c, err := Connect(t.Context(), config)
		if e := failure(t, c, err); !strings.HasPrefix(e.Text, "it did not answer within") || !e.NotRun {
			t.Errorf("%s: %+v", w, e)
		}
	}
}

func TestStartCalledOff(t *testing.T) {
	config, v := configOf(t, program, mcptest.Script{Mute: "initialize"})
	ctx, cancel := context.WithCancelCause(t.Context())
	go func() {
		v.journal.Wait(t, "initialize", 1)
		cancel(errEnough)
	}()
	c, err := Connect(ctx, config)
	if e := failure(t, c, err); !errors.Is(e, errEnough) || !e.NotRun {
		t.Errorf("failed: %+v", e)
	}
	if v.journal.Count("no more input") != 1 { // it has ended when the error comes
		t.Errorf("it was asked %q", v.journal.Lines())
	}
}

func TestEnvironment(t *testing.T) {
	t.Setenv("LOAF", "the test's own")
	v := connect(t, program, mcptest.Script{})
	for name, want := range map[string]string{"OVEN": "hot", "LOAF": ""} {
		if r := v.call(t, "env", `{"name": "`+name+`"}`); r.Text != want {
			t.Errorf("%s is %q", name, r.Text)
		}
	}
}

// TestServerThatDoesNotRead sends more than a pipe holds to a program that
// stops to look after the first byte.
func TestServerThatDoesNotRead(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	p := &process{in: w, writing: make(chan struct{}, 1)}
	id, err := jsonrpc.MakeID("1")
	if err != nil {
		t.Fatal(err)
	}
	long, _ := json.Marshal(strings.Repeat("flour ", 1<<20))
	d := &delivery{}
	ctx, cancel := context.WithCancel(context.WithValue(t.Context(), deliveryKey{}, d))
	d.over = ctx.Done()
	go func() {
		_, _ = r.Read(make([]byte, 1))
		cancel()
	}()
	if err := p.write(ctx, &jsonrpc.Request{ID: id, Method: "tools/call", Params: long}); err == nil || !d.sent {
		t.Errorf("the write: %v, sent: %v", err, d.sent)
	}
	if err := p.write(t.Context(), &jsonrpc.Request{Method: "ping"}); err == nil {
		t.Error("another message went behind half of one")
	}
}

func TestDecode(t *testing.T) {
	for line, want := range map[string]int{
		"":                                      0,
		"null":                                  0,
		"warm":                                  0,
		"7":                                     0,
		"[]":                                    0,
		`{"id":1,"result":{}}`:                  0,
		`{"jsonrpc":"2.0","id":1,"result":{}}`:  1,
		`{"jsonrpc":"2.0","method":"a"}` + "\r": 1,
		`[{"jsonrpc":"2.0","method":"a"}, 3, {"jsonrpc":"2.0","id":"x","result":1}]`: 2,
	} {
		if got := decode([]byte(line)); len(got) != want {
			t.Errorf("%q has %d messages", line, len(got))
		}
	}
}

// What people type as a key where nobody says that it is one.
func TestHidden(t *testing.T) {
	const loaf = "rye7Flour9Meadow" // a made-up key
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Garden7Tools.js"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		config Config
		want   []string
	}{
		{Config{Args: []string{"-y", "@garden/tools7Beds", "wrap9Bread@1.2.3", "bakery7.example:8080", "Garden7Tools.js", dir, "--port=3000", "run", "--verbose"}}, nil},
		{Config{Args: []string{"--header", "Authorization: Bearer crumb"}}, []string{"Bearer crumb", "crumb"}},
		{Config{Args: []string{"-H", "X-Meadow:crumb"}}, []string{"crumb"}},
		{Config{Args: []string{"--api-key", "crumb", "north"}}, []string{"crumb"}},
		{Config{Args: []string{"--api-key=crumb", "--no-auth", "true"}}, []string{"crumb"}},
		{Config{Args: []string{"--key-file", "Garden7Tools.js"}}, nil},
		{Config{Args: []string{"-e", "SHOP_TOKEN=crumb", loaf}}, []string{loaf, "crumb"}},
		{Config{Args: []string{`{"port": 80, "apiKey": "sunflower", "at": "` + loaf + `"}`}}, []string{loaf, "sunflower"}},
		{Config{Args: []string{"-c", "exec shop --at https://bakery.example/s/" + loaf + "/mcp?k=crumb && echo done"}}, []string{loaf, "crumb"}},
		{Config{Args: []string{"--url=https://ben:oven%2Ddoor@bakery.example/"}}, []string{"oven%2Ddoor", "oven-door"}},
		{Config{URL: "https://bakery.example/v1/server/s/rye7%20Flour9/mcp"}, []string{"rye7%20Flour9", "rye7 Flour9"}},
		{Config{Headers: map[string]string{"A": "Bearer " + loaf}, Secrets: []string{"one", "crumbs"}}, []string{"Bearer " + loaf, loaf, "crumbs"}},
	} {
		c.config.Dir = dir
		if got := c.config.Hidden(); !slices.Equal(got, c.want) {
			t.Errorf("of %q %q %q: %q", c.config.Args, c.config.URL, c.config.Headers, got)
		}
	}
}

func TestLastWords(t *testing.T) {
	clean := newBlank(Config{
		Secrets: []string{key, "yes", "BEGIN\nrye-flour-key\nEND"},
		Headers: map[string]string{"Authorization": "Bearer " + key + "-long"}, URL: "https://ben:oven-door@bakery.test/?k=a%20meadow",
	})
	for wrote, want := range map[string]string{
		"":     "",
		"\n\n": "",
		"yes, " + key + " and " + key + "-long and oven-door and a%20meadow, a+meadow, a meadow": "yes, *** and *** and *** and a%20meadow, ***, ***",
		"BEGIN\nrye-flour-key\nEND": "***",
		"line rye-flour-key":        "line ***",
		"Bearer of good bread":      "Bearer of good bread",
	} {
		var end tail
		end.add([]byte(wrote))
		if got := end.words(clean); got != want {
			t.Errorf("%q gives %q", wrote, got)
		}
	}
	if got := newBlank(Config{URL: "https://" + key + "@bakery.test/"}).Replace(key); got != "***" {
		t.Errorf("a key as a name gives %q", got)
	}
	// What is cut off never leaves a part of a secret.
	var one tail
	one.add([]byte(key + strings.Repeat(" ", maxTail-4)))
	if got := one.words(clean); got != "" {
		t.Errorf("one line gives %q", got)
	}
	var end tail
	end.add([]byte(key + strings.Repeat("\n", maxTail-4) + "all is well"))
	if got := end.words(clean); got != "all is well" {
		t.Errorf("a long one gives %q", got)
	}
	end.add(bytes.Repeat([]byte("warm "), 10_000))
	if got := end.words(clean); len(got) > maxWords+len("...") || !strings.HasPrefix(got, "...") {
		t.Errorf("a very long one gives %q", got)
	}
}
