package engine

import (
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
)

func TestManualSummaryAfterRewind(t *testing.T) {
	const request = "Check the recipe.\nResearch only, no edits."
	b := newBakery(t, nil, yes, yes, yes, fake.Reply{fake.Text("The recipe was checked.")}, yes)
	c := b.create()
	c.asks(request)
	b.must(c.Send(t.Context(), Prompt{Notes: []Note{{Kind: "status", Text: "Oven ready"}}}))
	c.ends(2)
	c.asks("Change the recipe")
	c.rewind(find(t, c.events(), says("Change the recipe")))
	c.compact("Mention the flour", false)
	c.ends(4)
	c.asks("What did you find?")
	got := blocks(t, b.last())
	text := textOf(t, got[len(got)-2])
	if !strings.Contains(text, "The recipe was checked.") || !strings.HasSuffix(text, "The user's last request, for context only. Do not repeat completed work:\n"+request) {
		t.Errorf("after compaction: %s", text)
	}
	for _, unwanted := range []string{"Change the recipe", "Oven ready", "Mention the flour"} {
		if strings.Contains(string(b.last().Body), unwanted) {
			t.Errorf("kept %q", unwanted)
		}
	}
	b.must(c.Close(t.Context()))
}

func TestManualSummaryWithLongRequest(t *testing.T) {
	b := newBakery(t, nil, yes, fake.Reply{fake.Text("Checked.")}, yes)
	b.tellSize(16000)
	c := b.create()
	c.asks("Research only.\n" + strings.Repeat("Check rye.\n", 500) + "No edits.")
	c.compact("", false)
	c.ends(2)
	c.asks("What did you find?")
	got := blocks(t, b.last())
	text := textOf(t, got[len(got)-2])
	_, prior, ok := strings.Cut(text, "</summary>")
	if !ok || len(prior) > share(16000)/3 || !strings.Contains(prior, "Research only.") || !strings.Contains(prior, `All of it is in "$DESHI_CHAT/log.jsonl"`) || !strings.HasSuffix(prior, "No edits.") {
		t.Errorf("after compaction: %s", text)
	}
	c.closeAndCompare()
}
