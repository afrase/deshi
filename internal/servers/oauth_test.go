package servers

import (
	"slices"
	"strings"
	"testing"
)

// What a sign-in needs to know is written as other agents have it.
func TestOAuth(t *testing.T) {
	entry := `{"url": "https://a.example", "oauth": {"clientId": "carp", "clientSecret": "${KEY}", "callbackPort": 8765,` +
		` "authServerMetadataUrl": "https://b.example/meta", "scopes": "swim dive"}}`
	s := one(t, projectFormat, entry)
	must(t, s.Err)
	want := OAuth{ClientID: "carp", ClientSecret: "${KEY}", CallbackPort: 8765, MetadataURL: "https://b.example/meta", Scopes: "swim dive"}
	if s.OAuth != want {
		t.Errorf("got %+v", s.OAuth)
	}
	filled, err := s.Fill([]string{"KEY=" + madeUp})
	must(t, err)
	if filled.OAuth.ClientSecret != madeUp || !slices.Contains(filled.Secrets(), madeUp) || s.OAuth != want {
		t.Errorf("got %+v, and the secrets %q", filled.OAuth, filled.Secrets())
	}
	other := s
	other.OAuth.ClientID = "pike"
	if s.Runs(other) {
		t.Error("another client is the same server")
	}
	if !s.SignsIn() {
		t.Error("nobody can sign in")
	}
	for _, name := range []string{"Authorization", "authorization"} {
		if (Server{Kind: Remote, Headers: map[string]string{name: "a"}}).SignsIn() {
			t.Errorf("with %s somebody can sign in", name)
		}
	}

	for entry, words := range map[string]string{
		`"` + madeUp + `"`:                     "oauth",
		`{"clientId": 123456}`:                 "clientId",
		`{"clientSecret": ["` + madeUp + `"]}`: "clientSecret",
		`{"callbackPort": 70000}`:              "callbackPort",
		`{"callbackPort": "8765"}`:             "callbackPort",
		`{"clientSecret": "` + madeUp + `"}`:   "a clientSecret without a clientId",
		`{"scopes": "a\nb"}`:                   "a line break",
	} {
		s := one(t, projectFormat, `{"url": "https://a.example", "oauth": `+entry+`}`)
		wantError(t, s.Err, words)
		if s.Err != nil && strings.Contains(s.Err.Error(), "123456") {
			t.Errorf("a value is in the error: %v", s.Err)
		}
	}
	// A program has none, and what is there for it is nobody's business.
	if s := one(t, projectFormat, `{"command": "a", "oauth": 5}`); s.Err != nil {
		t.Errorf("got %v", s.Err)
	}
	wantError(t, newStore(t).Save(Server{Name: "a", Kind: Local, Command: "a", OAuth: OAuth{ClientID: "carp"}}), "no oauth")
}

func TestOAuthIsSaved(t *testing.T) {
	s := newStore(t)
	write(t, s.Path(), `{"mcpServers":{"pond":{"url":"https://pond.example","oauth":{"deep":true,"clientId":"carp","callbackPort":80}}}}`)
	pond := listed(t, s)[0]
	pond.OAuth.ClientID, pond.OAuth.CallbackPort, pond.OAuth.Scopes = "pike", 0, "swim"
	must(t, s.Save(pond))
	want := `{"mcpServers":{"pond":{"url":"https://pond.example","oauth":{"deep":true,"clientId":"pike","scopes":"swim"},"type":"http"}}}`
	if got := squeezed(t, s.Path()); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	must(t, s.Save(Server{Name: "mill", Kind: Remote, URL: "https://mill.example", OAuth: OAuth{ClientID: "miller", CallbackPort: 8765}}))
	if got := listed(t, s)[1].OAuth; got != (OAuth{ClientID: "miller", CallbackPort: 8765}) {
		t.Errorf("got %+v", got)
	}
}
