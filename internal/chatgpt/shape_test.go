package chatgpt

import "testing"

// What can't be read in the list of a plan can't be read in the one that is made of it.
func TestListedKeepsTheGaps(t *testing.T) {
	got := string(listed([]byte(`{"models":[7,{"slug":"rye","visibility":"hide"},
		{"slug":"loaf","visibility":"list","supported_reasoning_levels":"low"},
		{"slug":"bun","visibility":"list","context_window":9,"supported_reasoning_levels":[{"effort":"low"}]}]}`)))
	want := `{"data":[{"id":"","supported_endpoints":null},` +
		`{"id":"loaf","supported_endpoints":["/v1/responses"],"reasoning":"unreadable"},` +
		`{"id":"bun","supported_endpoints":["/v1/responses"],"context_length":9,"reasoning":{"supported_efforts":["low"]}}]}`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
