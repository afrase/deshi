package signin

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestBearerChallenge(t *testing.T) {
	const address = "https://oven.example/meta?a=1,b=2"
	headers := []string{
		`Basic realm="not Bearer"`,
		`Basic realm="with,comma", bEaReR realm="a\"b", resource_metadata="` + address + `", error=insufficient_scope, Scope = "bread rolls", Digest realm="other"`,
	}
	got := bearer(headers)
	if len(got) != 4 || got["realm"] != `a"b` || got["resource_metadata"] != address || !slices.Equal(WantsMore(headers), []string{"bread", "rolls"}) {
		t.Errorf("challenge: %q", got)
	}
	if !Offers([]string{"Basic", "Bearer"}) || len(WantsMore([]string{`Bearer error="invalid_token", scope="rolls"`})) != 0 {
		t.Error("a request for a token is not a request for more scopes")
	}
	for _, bad := range []string{`Basic realm="Bearer"`, `Bearer scope="unclosed`, `Bearer scope=`, `Bearer scope="a" trailing`} {
		if Offers([]string{bad}) {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestIssuerDiscovery(t *testing.T) {
	want := []string{"/.well-known/oauth-authorization-server/oven", "/.well-known/openid-configuration/oven", "/oven/.well-known/openid-configuration"}
	for _, different := range []bool{false, true} {
		var mu sync.Mutex
		var paths []string
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			paths = append(paths, r.URL.Path)
			mu.Unlock()
			issuer := "http://" + r.Host + "/oven"
			if different {
				issuer = "https://other.example"
			} else if r.URL.Path != want[2] {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if err := json.NewEncoder(w).Encode(map[string]string{"issuer": issuer}); err != nil {
				t.Error(err)
			}
		}))
		t.Cleanup(s.Close)
		a, err := newAgent(Server{URL: s.URL}, s.Client(), func(text string) string { return text })
		must(t, err)
		meta, err := a.metadata(t.Context(), s.URL+"/oven/")
		mu.Lock()
		if different {
			if err == nil || !strings.Contains(err.Error(), "another issuer") || !slices.Equal(paths, want[:1]) {
				t.Errorf("mismatched issuer: %v, %q", err, paths)
			}
		} else if err != nil || meta == nil || meta.Issuer != s.URL+"/oven" || !slices.Equal(paths, want) {
			t.Errorf("issuer: %+v, %v, %q", meta, err, paths)
		}
		mu.Unlock()
	}
}

func TestUnquotedChallenge(t *testing.T) {
	const address = "https://oven.example/meta?room=1&loaf=2"
	for params, want := range map[string][]string{
		`scope=files:read`:                                         {"files:read"},
		`scope=files:read files:write`:                             {"files:read", "files:write"},
		`error_description=Please sign in again, scope=files:read`: {"files:read"},
		`Scope=first, scope=last, realm=oven, realm=oven`:          {"last"},
	} {
		challenge := []string{`Bearer ` + params + `, resource_metadata=` + address + `, error=insufficient_scope`}
		if bearer(challenge)["resource_metadata"] != address || !slices.Equal(WantsMore(challenge), want) {
			t.Errorf("%s: %q", params, bearer(challenge))
		}
	}
}

func TestSignInAddresses(t *testing.T) {
	a, err := newAgent(Server{URL: "https://oven.example"}, http.DefaultClient, nil)
	must(t, err)
	for _, host := range []string{"10.0.0.5", "10.0.0.5.", "172.20.1.2", "192.168.0.5", "169.254.1.2", "100.64.1.2", "224.0.0.1", "0.0.0.0",
		"[::]", "[::1]", "[::ffff:10.1.1.1]", "[fc00::1]", "[fe80::1%25en0]", "[ff02::1]"} {
		if a.safe("https://"+host+"/auth") == nil {
			t.Errorf("allowed non-public address %s", host)
		}
	}
	// With no transport, reaching the network would fail this test.
	if _, err := (&agent{}).metadata(t.Context(), "https://10.0.0.5"); err == nil {
		t.Error("accepted a private issuer")
	}
	meta := &authMetadata{Issuer: "https://oven.example", AuthorizationEndpoint: "https://oven.example/start", TokenEndpoint: "https://10.0.0.5/token", CodeChallengeMethodsSupported: []string{"S256"}}
	if a.checkMeta(meta) == nil {
		t.Error("accepted a private token endpoint")
	}
	from, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://oven.example/meta", http.NoBody)
	must(t, err)
	to, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://10.0.0.5/meta", http.NoBody)
	must(t, err)
	if a.follow(to, []*http.Request{from}) == nil {
		t.Error("allowed a redirect to a private address")
	}
	local, err := newAgent(Server{URL: "http://127.0.0.1:1234"}, http.DefaultClient, nil)
	must(t, err)
	must(t, local.safe("http://[::1]:1234/meta"))
}

// pages serves invented addresses without resolving or contacting them.
type pages map[string]string

func (p pages) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		_ = r.Body.Close()
	}
	body, ok := p[r.URL.String()]
	status := http.StatusOK
	if !ok {
		status = http.StatusNotFound
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func TestConfiguredPrivateOrigins(t *testing.T) {
	const (
		oven      = "https://10.0.0.5"
		login     = "https://login.example"
		private   = "https://[fd00::5]:8080"
		wellKnown = "/.well-known/oauth-authorization-server"
		resource  = "/.well-known/oauth-protected-resource/mcp"
	)
	for name, test := range map[string]struct{ server, named, given, issuer string }{
		"public issuer":       {oven, login, "", login},
		"own issuer":          {oven, "", "", oven},
		"configured metadata": {"https://oven.example", "", private + "/meta", private},
	} {
		t.Run(name, func(t *testing.T) {
			s := Server{URL: test.server + "/mcp", MetadataURL: test.given}
			at := test.given
			if at == "" {
				at = test.issuer + wellKnown
			}
			p := pages{
				at: fmt.Sprintf(`{"issuer":%q,"authorization_endpoint":%q,"token_endpoint":%q,"code_challenge_methods_supported":["S256"]}`,
					test.issuer, test.issuer+"/auth", test.issuer+"/token"),
				test.issuer + "/token": `{"access_token":"fresh","token_type":"Bearer"}`,
			}
			if test.named != "" {
				p[test.server+resource] = fmt.Sprintf(`{"resource":%q,"authorization_servers":[%q]}`, s.URL, test.named)
			}
			a, err := newAgent(s, &http.Client{Transport: p}, func(text string) string { return text })
			must(t, err)
			where, err := a.discover(t.Context(), s)
			must(t, err)
			if where.server.Issuer != test.issuer {
				t.Fatalf("issuer: %s", where.server.Issuer)
			}
			g, err := a.refresh(t.Context(), grant{Refresh: "yesterday", TokenURL: where.server.TokenEndpoint, Resource: s.URL})
			must(t, err)
			if g.Access != "fresh" {
				t.Error("the token wasn't renewed")
			}
			for _, other := range []string{"http://10.0.0.5", "https://10.0.0.6", oven + ":8443", "https://[fd00::5]", "https://localhost"} {
				if a.safe(other) == nil {
					t.Errorf("allowed %s", other)
				}
			}
		})
	}
}
