package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
)

func TestInspectChat(t *testing.T) {
	s := newShop(t, fake.Reply{fake.Text("Sourdough")})
	s.connect()
	_, line, _ := s.run("-p", "Bake", "--model", "work/baker-1")
	id := chatID(t, line)
	for _, args := range [][]string{{"context", id}, {"context", id, "--text"}, {"capabilities", id}, {"usage", id}, {"usage"}} {
		out, _, code := s.run(args...)
		if code != 0 || !json.Valid([]byte(out)) {
			t.Fatalf("%s: exit %d", args, code)
		}
		if strings.Contains(out, "Sourdough") != (len(args) == 3) {
			t.Errorf("unexpected text for %s", args)
		}
		if strings.Contains(out, "Bake") != (len(args) == 3) {
			t.Errorf("the message is in %s", args)
		}
		if args[0] == "usage" && !strings.Contains(out, `"requests":1`) {
			t.Error("missed the request")
		}
	}
}
