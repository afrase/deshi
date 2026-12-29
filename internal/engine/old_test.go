package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
)

// What an older version left goes on: its chats over the API that they had, and
// its connections with the path and the key as they went out then. Only of a
// model that nobody says anything of a new chat finds out the API as any does.
func TestTheFilesOfAnOlderVersion(t *testing.T) {
	b := newBakery(t, nil, fake.Reply{fake.Thinking("Hm"), fake.Text("Yes.")}, fake.Reply{fake.Text("Yes.")}, fake.Reply{fake.Text("Yes.")}, fake.Reply{fake.Text("Yes.")})
	b.server.SetAPIs("messages")
	b.server.SetKeyHeader("X-Api-Key")
	b.server.SetModels(fake.Model{ID: "baker-1", Adaptive: true, Efforts: []string{"high"}}, fake.Model{ID: "loaf", Silent: true})
	connections, err := b.Connections()
	b.must(err)
	url := connections[0].BaseURL
	write := func(name, text string) {
		b.must(os.WriteFile(filepath.Join(b.config.Home, name), []byte(text), 0o600))
	}
	write("connections.json", fmt.Sprintf(`{"connections":[{"name":"work","api":"messages","url":%q,"key_for":%q}]}`, url, url))
	write("models.json", fmt.Sprintf(`{"work":{"from":"messages %s","models":[{"id":"baker-1","adaptive":true,"efforts":["high"]},{"id":"loaf"}]}}`, url))

	old := b.written(log.Options{Connection: "work", API: "messages", URL: url, Model: "loaf"}, log.Turn{Turn: 1}, log.Input{Text: "Bake"}, log.End{Turn: 1, How: "stopped"})
	old.asks("Go on")
	b.create().asks("Bake")
	if got := b.asked(); got != "MM" {
		t.Errorf("it was asked over %s", got)
	}
	fresh := b.createSilent("")
	fresh.asks("Bake")
	if o := fresh.events(); count(o, func(e TurnEnded) bool { return e.How == "done" }) != 1 {
		t.Errorf("it went\n%s", script(o))
	}
	if got := b.asked(); !strings.HasPrefix(got, "MMR") || !strings.HasSuffix(got, "M") {
		t.Errorf("then it was asked over %s", got)
	}
	last := b.last()
	if last.Path != "/v1/messages" || last.Header.Get("X-Api-Key") != secret {
		t.Errorf("the last request went to %s with %v", last.Path, last.Header)
	}
	data, err := os.ReadFile(filepath.Join(b.config.Home, "connections.json"))
	b.must(err)
	if !strings.Contains(string(data), `"api":"messages"`) || strings.Contains(string(data), "speaks") {
		t.Errorf("the file is %s", data)
	}
	old.closeAndCompare()
}
