package mcptest

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Crumb is in all that a Gate gives away and that nobody may show: codes, tokens
// and secrets.
const Crumb = "crumb-of-rye"

// Rules say how a Gate behaves. The zero Rules do everything as the protocol
// wants it, and an access token never runs out.
type Rules struct {
	Silent         bool   // it doesn't say who lets people in, so it has to do it itself
	NoSignIn       bool   // nor does it know how
	NoRegistration bool   // it registers nobody
	NoPKCE         bool   // it doesn't say that it knows it
	NoRevocation   bool   // it takes nothing back
	NoRefresh      bool   // it gives no refresh token
	Client         string // one that is registered by hand
	Secret         string // its secret, or that of each client that registers
	Method         string // how clients say who they are; "" is by nothing but the name
	Scopes         string // that it asks for with a 401
	More           string // that a call of the tool count needs too
	Resource       string // what it says that it is; "" is the truth
	Issuer         string // what it says in the browser who it is; "" is the truth
	Expires        int    // seconds of an access token
	Deny           string // the error that the browser comes back with
	Status         int    // of each answer for a refresh token
	Error          string // the error in it
	Odd            bool   // it writes what is beside a token in another form than it should
	Known          bool   // it asks nobody for a token but for calls
}

// Gate stands before a tool server and lets in only who has a token of it. It is
// its own authorization server. It writes down what it is asked for.
type Gate struct {
	next    http.Handler
	journal *Journal

	mu      sync.Mutex
	rules   Rules
	made    int
	clients map[string]string // the address to come back to, by id
	codes   map[string]url.Values
	access  map[string]string // the scopes, by token
	refresh map[string]string
	spent   map[string]bool // refresh tokens that were used
	seen    []http.Header   // of the requests for the tool server
}

// NewGate makes one.
func NewGate(next http.Handler, journal *Journal, rules Rules) *Gate {
	return &Gate{
		next: next, journal: journal, rules: rules, clients: map[string]string{}, codes: map[string]url.Values{},
		access: map[string]string{}, refresh: map[string]string{}, spent: map[string]bool{},
	}
}

// Change gives it other rules.
func (g *Gate) Change(change func(*Rules)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	change(&g.rules)
}

// Expire ends all access tokens, and all refresh tokens too if they are asked for.
func (g *Gate) Expire(refresh bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	clear(g.access)
	if refresh {
		clear(g.refresh)
	}
}

// Seen gives the headers of all requests for the tool server.
func (g *Gate) Seen() []http.Header {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.seen)
}

// secret makes one that is told from all others. The caller holds the lock.
func (g *Gate) secret(kind string) string {
	g.made++
	return fmt.Sprintf("%s-%s-%d-%s", Crumb, kind, g.made, rand.Text())
}

func (g *Gate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	base := "http://" + r.Host
	switch {
	case strings.HasPrefix(r.URL.Path, "/.well-known/oauth-protected-resource"):
		g.resource(w, base)
	case strings.HasPrefix(r.URL.Path, "/.well-known/oauth-authorization-server"):
		g.meta(w, base)
	case r.URL.Path == "/register" && r.Method == http.MethodPost:
		g.register(w, r)
	case r.URL.Path == "/authorize":
		g.authorize(w, r, base)
	case r.URL.Path == "/token" && r.Method == http.MethodPost:
		g.token(w, r, base)
	case r.URL.Path == "/revoke" && r.Method == http.MethodPost:
		g.revoke(w, r)
	case strings.HasPrefix(r.URL.Path, "/.well-known/"):
		http.NotFound(w, r)
	default:
		if g.lets(w, r, base) {
			g.mu.Unlock() // a call may take long
			g.next.ServeHTTP(w, r)
			return
		}
	}
	g.mu.Unlock()
}

func tell(w http.ResponseWriter, status int, body object) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(encode(body)) // nobody may be there any more
}

func (g *Gate) resource(w http.ResponseWriter, base string) {
	if g.rules.Silent {
		http.Error(w, "nothing here", http.StatusNotFound)
		return
	}
	is := g.rules.Resource
	if is == "" {
		is = base + "/mcp"
	}
	tell(w, http.StatusOK, object{"resource": is, "authorization_servers": []string{base}, "scopes_supported": []string{"bread"}})
}

func (g *Gate) meta(w http.ResponseWriter, base string) {
	if g.rules.NoSignIn {
		http.Error(w, "nothing here", http.StatusNotFound)
		return
	}
	method := g.rules.Method
	if method == "" {
		method = "none"
	}
	m := object{
		"issuer": base, "authorization_endpoint": base + "/authorize?oven=2", "token_endpoint": base + "/token",
		"response_types_supported": []string{"code"}, "token_endpoint_auth_methods_supported": []string{method},
		"scopes_supported": []string{"bread", "offline_access"},
		"authorization_response_iss_parameter_supported": true,
	}
	if !g.rules.NoPKCE {
		m["code_challenge_methods_supported"] = []string{"S256"}
	}
	if !g.rules.NoRegistration {
		m["registration_endpoint"] = base + "/register"
	}
	if !g.rules.NoRevocation {
		m["revocation_endpoint"] = base + "/revoke"
	}
	tell(w, http.StatusOK, m)
}

func (g *Gate) register(w http.ResponseWriter, r *http.Request) {
	var asked struct {
		Redirects []string `json:"redirect_uris"`
		Type      string   `json:"application_type"`
	}
	if err := json.NewDecoder(r.Body).Decode(&asked); err != nil || len(asked.Redirects) != 1 || asked.Type != "native" {
		tell(w, http.StatusBadRequest, object{"error": "invalid_client_metadata"})
		return
	}
	g.made++
	id := fmt.Sprintf("client-%d", g.made)
	g.clients[id] = asked.Redirects[0]
	g.journal.write("register " + id)
	got := object{"client_id": id, "redirect_uris": asked.Redirects}
	if g.rules.Method != "" {
		g.rules.Secret = g.secret("secret")
		got["client_secret"], got["client_secret_expires_at"], got["token_endpoint_auth_method"] = g.rules.Secret, 0, g.rules.Method
	}
	if g.rules.Odd {
		got["client_secret_expires_at"] = "never"
	}
	tell(w, http.StatusCreated, got)
}

// authorize is what the browser gets. The user says yes at once.
func (g *Gate) authorize(w http.ResponseWriter, r *http.Request, base string) {
	q := r.URL.Query()
	back, known := g.clients[q.Get("client_id")]
	if !known && q.Get("client_id") == g.rules.Client && g.rules.Client != "" {
		back, known = q.Get("redirect_uri"), true
	}
	g.journal.write("authorize " + q.Get("scope"))
	is := base + "/mcp"
	if g.rules.Resource != "" {
		is = g.rules.Resource
	}
	if !known || back != q.Get("redirect_uri") || q.Get("resource") != is || q.Get("code_challenge_method") != "S256" ||
		q.Get("oven") != "2" || q.Get("response_type") != "code" {
		http.Error(w, "this is no way to come in", http.StatusBadRequest)
		return
	}
	issuer := g.rules.Issuer
	if issuer == "" {
		issuer = base
	}
	came := url.Values{"state": {q.Get("state")}, "iss": {issuer}}
	if g.rules.Deny != "" {
		came.Set("error", g.rules.Deny)
		came.Set("error_description", "the baker said no")
	} else {
		code := g.secret("code")
		g.codes[code] = q
		came.Set("code", code)
	}
	http.Redirect(w, r, back+"?"+came.Encode(), http.StatusFound) //nolint:gosec // the client has registered it
}

// client gives the one that a request is from, "" if it doesn't prove it.
func (g *Gate) client(r *http.Request) string {
	id, secret, method := r.PostFormValue("client_id"), r.PostFormValue("client_secret"), "client_secret_post"
	if user, password, ok := r.BasicAuth(); ok {
		id, _ = url.QueryUnescape(user)
		secret, _ = url.QueryUnescape(password)
		method = "client_secret_basic"
	} else if secret == "" {
		method = ""
	}
	if _, known := g.clients[id]; (known || id == g.rules.Client) && secret == g.rules.Secret && method == g.rules.Method {
		return id
	}
	return ""
}

func (g *Gate) token(w http.ResponseWriter, r *http.Request, base string) {
	refuse := func(status int, code string) {
		// It says too much, as some do.
		tell(w, status, object{"error": code, "error_description": "not with " + r.PostFormValue("refresh_token") + r.PostFormValue("code")})
	}
	id := g.client(r)
	if id == "" {
		g.journal.write("unknown client")
		refuse(http.StatusUnauthorized, "invalid_client")
		return
	}
	is := base + "/mcp"
	if g.rules.Resource != "" {
		is = g.rules.Resource
	}
	if r.PostFormValue("resource") != is {
		refuse(http.StatusBadRequest, "invalid_target")
		return
	}
	var scope string
	switch r.PostFormValue("grant_type") {
	case "authorization_code":
		g.journal.write("code")
		q := g.codes[r.PostFormValue("code")]
		delete(g.codes, r.PostFormValue("code"))
		sum := sha256.Sum256([]byte(r.PostFormValue("code_verifier")))
		if q == nil || q.Get("client_id") != id || q.Get("redirect_uri") != r.PostFormValue("redirect_uri") ||
			q.Get("code_challenge") != base64.RawURLEncoding.EncodeToString(sum[:]) {
			refuse(http.StatusBadRequest, "invalid_grant")
			return
		}
		scope = q.Get("scope")
	case "refresh_token":
		g.journal.write("refresh")
		old := r.PostFormValue("refresh_token")
		if g.spent[old] {
			g.journal.write("a refresh token came twice")
		}
		if g.rules.Status != 0 {
			refuse(g.rules.Status, g.rules.Error)
			return
		}
		was, ok := g.refresh[old]
		if !ok {
			refuse(http.StatusBadRequest, "invalid_grant")
			return
		}
		delete(g.refresh, old)
		g.spent[old] = true
		scope = was
	default:
		refuse(http.StatusBadRequest, "unsupported_grant_type")
		return
	}
	access := g.secret("access")
	g.access[access] = scope
	got := object{"access_token": access, "token_type": "bearer", "scope": scope}
	if g.rules.Expires != 0 {
		got["expires_in"] = strconv.Itoa(g.rules.Expires) // some send it as a text
	}
	if g.rules.Odd {
		got["expires_in"], got["scope"], got["token_type"] = "", []string{"bread", "salt"}, nil
	}
	if !g.rules.NoRefresh {
		refresh := g.secret("refresh")
		g.refresh[refresh] = scope
		got["refresh_token"] = refresh
	}
	tell(w, http.StatusOK, got)
}

func (g *Gate) revoke(w http.ResponseWriter, r *http.Request) {
	token, hint := r.PostFormValue("token"), r.PostFormValue("token_type_hint")
	if g.client(r) == "" {
		tell(w, http.StatusUnauthorized, object{"error": "invalid_client"})
		return
	}
	if g.access[token] == "" && g.refresh[token] == "" {
		hint = "nothing"
	}
	g.journal.write("revoke " + hint)
	delete(g.access, token)
	delete(g.refresh, token)
}

// lets says whether a request may go on to the tool server.
func (g *Gate) lets(w http.ResponseWriter, r *http.Request, base string) bool {
	g.seen = append(g.seen, r.Header.Clone())
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(strings.NewReader(string(body)))
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	scope, ok := g.access[token]
	called := strings.Contains(string(body), `"tools/call"`)
	about := ""
	if !g.rules.Silent {
		about = fmt.Sprintf(`, resource_metadata="%s/.well-known/oauth-protected-resource/mcp"`, base)
	}
	switch {
	case !ok && (called || !g.rules.Known):
		if g.rules.Scopes != "" {
			about += fmt.Sprintf(`, scope=%q`, g.rules.Scopes)
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="bakery"`+about)
		http.Error(w, "nobody knows "+token, http.StatusUnauthorized)
		return false
	case called && g.rules.More != "" && strings.Contains(string(body), `"count"`) && !slices.Contains(strings.Fields(scope), g.rules.More):
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer error="insufficient_scope", scope=%q`, g.rules.More))
		http.Error(w, "not with "+token, http.StatusForbidden)
		return false
	}
	return true
}
