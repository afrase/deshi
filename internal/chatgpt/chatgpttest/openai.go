// Package chatgpttest is OpenAI for tests: its sign-in, and its API as a ChatGPT plan
// may use it. It checks each request against what OpenAI documents.
package chatgpttest

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/orderedjson"
)

// Crumb is in every secret that it gives away, so that a test can look for them.
const Crumb = "crumb-of-a-secret"

const (
	issuer   = "https://auth.openai.com"
	resource = "https://api.openai.com/v1"
	scopes   = "openid profile email offline_access resource.invoke chatgpt.tokens.use.direct"
)

// OpenAI answers for its two hosts. A test sets the fields under Do.
type OpenAI struct {
	URL string
	// API plays the replies, as a server that takes a key. It sees each request as if it
	// had come with its tools in their usual field.
	API *fake.Server

	// Who signs in, and what the user or OpenAI does.
	Subject, Email string
	Problem        string // that the browser brings, as "access_denied"
	Withhold       string // a scope that isn't allowed
	OddAudience    bool   // it is for us and for something that is no client
	BadIdentity    bool   // the ID token is signed by somebody else
	// Refuse answers requests to the API in this way, as long as it is set.
	Refuse *Refusal
	// Renewals answers renewals in this way, as long as it is set.
	Renewals *Refusal
	NoRevoke bool
	// NoTools says that requests have to come without tools. Else they have to have some.
	NoTools bool

	t       testing.TB
	mu      sync.Mutex
	key     *rsa.PrivateKey
	n       int
	codes   map[string]url.Values // the questions of the browser, by the code for them
	access  map[string]bool       // the tokens that are good
	refresh map[string]string     // the good ones, with the client of each
	journal []string
	wrong   []string
}

// Refusal is an answer that is an error.
type Refusal struct {
	Status int
	Body   string
}

// New starts one, which plays that script. The test fails for each request that OpenAI
// would not have taken.
func New(tb testing.TB, script ...fake.Step) *OpenAI {
	tb.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		tb.Fatal(err)
	}
	o := &OpenAI{
		t: tb, API: fake.New(script...), Subject: "user-rye", Email: "rye@bakery.example", key: key,
		codes: map[string]url.Values{}, access: map[string]bool{}, refresh: map[string]string{},
	}
	web := httptest.NewServer(o)
	o.URL = web.URL
	tb.Cleanup(func() {
		web.Close()
		for _, wrong := range append(o.wrong, o.API.Violations()...) {
			tb.Errorf("OpenAI would not take it: %s", wrong)
		}
	})
	return o
}

// Client leads what is for OpenAI to the one at that address, and nothing to the real one.
func Client(address string) *http.Client {
	return &http.Client{Transport: detour(address)}
}

type detour string

func (d detour) RoundTrip(req *http.Request) (*http.Response, error) {
	if host := req.URL.Host; host == "auth.openai.com" || host == "api.openai.com" {
		to, err := url.Parse(string(d))
		if err != nil {
			return nil, err
		}
		req = req.Clone(req.Context())
		req.Host, req.URL.Scheme, req.URL.Host = host, to.Scheme, to.Host
	}
	if req.URL.Hostname() != "127.0.0.1" {
		return nil, fmt.Errorf("a test asked for %s", req.URL.Host)
	}
	return http.DefaultTransport.RoundTrip(req)
}

// Browser goes to an address as that of a user who signs in.
func (o *OpenAI) Browser(address string) error {
	req, err := http.NewRequest(http.MethodGet, address, http.NoBody) //nolint:noctx // it is over at once
	if err != nil {
		return err
	}
	resp, err := Client(o.URL).Do(req)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// Do changes how it acts.
func (o *OpenAI) Do(change func()) {
	o.mu.Lock()
	defer o.mu.Unlock()
	change()
}

// Expire makes the access tokens bad that are out there. With all, nobody can renew them
// either, as after the user has disconnected the program.
func (o *OpenAI) Expire(all bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	clear(o.access)
	if all {
		clear(o.refresh)
	}
}

// Count says how often that was done: "register", "sign in", "renew", "revoke" or "list".
func (o *OpenAI) Count(what string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := 0
	for _, done := range o.journal {
		if done == what {
			n++
		}
	}
	return n
}

func (o *OpenAI) badf(format string, args ...any) {
	o.wrong = append(o.wrong, fmt.Sprintf(format, args...))
}

func (o *OpenAI) secret(kind string) string {
	o.n++
	return fmt.Sprintf("%s-%s-%d", kind, Crumb, o.n)
}

// ServeHTTP answers for both hosts.
func (o *OpenAI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	o.mu.Lock()
	defer o.mu.Unlock()
	switch r.Method + " " + r.Host + r.URL.Path {
	case "GET auth.openai.com/api/accounts/authorize":
		o.authorize(w, r)
	case "POST auth.openai.com/api/accounts/oauth/token":
		o.token(w, r)
	case "POST auth.openai.com/api/accounts/oauth/revoke":
		o.revoke(w, r)
	case "GET auth.openai.com/.well-known/openid-configuration":
		write(w, http.StatusOK, map[string]any{
			"issuer": issuer, "jwks_uri": issuer + "/.well-known/jwks.json", "revocation_endpoint": issuer + "/api/accounts/oauth/revoke",
		})
	case "GET auth.openai.com/.well-known/jwks.json":
		write(w, http.StatusOK, map[string]any{"keys": []any{map[string]string{
			"kty": "RSA", "kid": "oven", "alg": "RS256", "n": encode(o.key.N.Bytes()), "e": encode(big.NewInt(int64(o.key.E)).Bytes()),
		}}})
	case "GET api.openai.com/v1/models", "POST api.openai.com/v1/responses":
		o.api(w, r)
	default:
		o.badf("%s %s%s: no such address", r.Method, r.Host, r.URL.Path)
		http.NotFound(w, r)
	}
}

func encode(data []byte) string { return base64.RawURLEncoding.EncodeToString(data) }

func write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v) //nolint:errchkjson // the client may be gone
}

func (o *OpenAI) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	back, err := url.Parse(q.Get("redirect_uri"))
	isNew := q.Get("client_id") == "dynamic_agent_client"
	switch {
	case err != nil || back.Scheme != "http" || back.Hostname() != "127.0.0.1" || back.Path != "/auth/callback":
		o.badf("the browser would come back to %q", q.Get("redirect_uri"))
	case q.Get("scope") != scopes || q.Get("resource") != resource || q.Get("response_type") != "code":
		o.badf("it asked for %v", q)
	case q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256" || q.Get("state") == "" || q.Get("nonce") == "":
		o.badf("the sign-in is not safe: %v", q)
	case !strings.HasPrefix(q.Get("ext_agent_host_id"), "urn:uuid:"):
		o.badf("the host is %q", q.Get("ext_agent_host_id"))
	case isNew != (q.Get("agent_name_hint") == "Deshi"):
		o.badf("the name is %q for the client %q", q.Get("agent_name_hint"), q.Get("client_id"))
	case strings.Contains(r.URL.RawQuery, Crumb):
		o.badf("a secret is in the address for the browser")
	}
	answer := url.Values{"state": {q.Get("state")}, "iss": {issuer}}
	client := q.Get("client_id")
	switch {
	case o.Problem != "":
		answer.Set("error", o.Problem)
	case isNew:
		o.n++
		client = fmt.Sprintf("oaiapp_%d", o.n)
		o.journal = append(o.journal, "register")
		answer.Set("client_id", client)
		fallthrough
	default:
		code := o.secret("code")
		q.Set("client_id", client)
		o.codes[code] = q
		answer.Set("code", code)
	}
	back.RawQuery = answer.Encode()
	http.Redirect(w, r, back.String(), http.StatusFound) //nolint:gosec // the test gave the address
}

func (o *OpenAI) token(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	client := r.PostForm.Get("client_id")
	if r.PostForm.Get("resource") != resource {
		o.badf("a token for %q", r.PostForm.Get("resource"))
	}
	scope := strings.TrimSpace(strings.Replace(" "+scopes, " "+o.Withhold, "", min(1, len(o.Withhold))))
	answer := map[string]any{"token_type": "Bearer", "expires_in": 3600, "scope": scope}
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		code := r.PostForm.Get("code")
		asked, ok := o.codes[code]
		delete(o.codes, code)
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if !ok || asked.Get("client_id") != client || asked.Get("redirect_uri") != r.PostForm.Get("redirect_uri") || asked.Get("code_challenge") != encode(sum[:]) {
			o.badf("a code that is not good")
			write(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
		o.journal = append(o.journal, "sign in")
		answer["id_token"] = o.identity(client, asked.Get("nonce"))
	case "refresh_token":
		token := r.PostForm.Get("refresh_token")
		if o.Renewals != nil {
			w.WriteHeader(o.Renewals.Status)
			_, _ = io.WriteString(w, o.Renewals.Body)
			return
		}
		if o.refresh[token] != client {
			write(w, http.StatusUnauthorized, map[string]any{"error": map[string]string{"code": "refresh_token_reused", "message": "not " + token}})
			return
		}
		delete(o.refresh, token)
		o.journal = append(o.journal, "renew")
	default:
		o.badf("the grant type %q", r.PostForm.Get("grant_type"))
	}
	access, refresh := o.secret("access"), o.secret("refresh")
	o.access[access], o.refresh[refresh] = true, client
	answer["access_token"], answer["refresh_token"] = access, refresh
	write(w, http.StatusOK, answer)
}

func (o *OpenAI) identity(client, nonce string) string {
	part := func(v any) string {
		data, _ := json.Marshal(v) //nolint:errchkjson // it has only texts and numbers
		return encode(data)
	}
	var audience any = client
	if o.OddAudience {
		audience = []any{client, 7}
	}
	text := part(map[string]string{"alg": "RS256", "kid": "oven"}) + "." + part(map[string]any{
		"iss": issuer, "aud": audience, "azp": client, "sub": o.Subject, "email": o.Email, "nonce": nonce, "exp": 4_000_000_000,
	})
	key := o.key
	if o.BadIdentity {
		key, _ = rsa.GenerateKey(rand.Reader, 2048)
	}
	sum := sha256.Sum256([]byte(text))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		o.badf("%v", err)
	}
	return text + "." + encode(signature)
}

func (o *OpenAI) revoke(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	if o.NoRevoke {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	token := r.PostForm.Get("token")
	if r.PostForm.Get("token_type_hint") != "refresh_token" || o.refresh[token] != r.PostForm.Get("client_id") {
		o.badf("a revocation of nothing: %q", r.PostForm.Get("token_type_hint"))
	}
	delete(o.refresh, token)
	clear(o.access)
	o.journal = append(o.journal, "revoke")
}

// unsupported are the fields that OpenAI documents as such for a plan.
var unsupported = []string{
	"background", "conversation", "max_output_tokens", "max_tool_calls", "metadata", "moderation", "multi_agent", "prompt",
	"prompt_cache_retention", "safety_identifier", "temperature", "top_logprobs", "top_p", "truncation", "user", "previous_response_id",
	"tools", // which takes no plain function
}

func (o *OpenAI) api(w http.ResponseWriter, r *http.Request) {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if r.Header.Get("X-Api-Key") != "" {
		o.badf("a key beside the token")
	}
	switch {
	case !o.access[token]:
		write(w, http.StatusUnauthorized, map[string]string{"detail": "not " + token})
		return
	case o.Refuse != nil:
		w.Header().Set("X-Request-ID", "req_plan")
		w.WriteHeader(o.Refuse.Status)
		_, _ = io.WriteString(w, strings.ReplaceAll(o.Refuse.Body, "TOKEN", token)) //nolint:gosec // no browser reads it
		return
	case r.Method == http.MethodGet:
		o.journal = append(o.journal, "list")
		_, _ = io.WriteString(w, `{"models":[
			{"slug":"baker-1","display_name":"Baker","visibility":"list","context_window":200000,"supported_reasoning_levels":[{"effort":"low"},{"effort":"high"}]},
			{"slug":"gardener-1","display_name":"Gardener","visibility":"list"},
			{"slug":"cellar-1","display_name":"Cellar","visibility":"hide"}]}`)
		return
	}
	body, _ := io.ReadAll(r.Body)
	usual, err := o.usual(body)
	if err != nil {
		o.badf("%v in %.300s", err, body)
		write(w, http.StatusBadRequest, map[string]any{"error": map[string]string{"code": "subscription_sharing_unsupported_capability", "message": err.Error()}})
		return
	}
	r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(usual)), int64(len(usual))
	// The key is one that the fake server takes. A reply may take long.
	r.Header.Set("Authorization", "Bearer a-key-for-the-fake")
	o.mu.Unlock()
	defer o.mu.Lock()
	o.API.ServeHTTP(w, r)
}

// usual checks a request, and puts the tools back into their usual field.
func (o *OpenAI) usual(body []byte) ([]byte, error) {
	all, err := orderedjson.ParseObject(body)
	if err != nil {
		return nil, err
	}
	for _, f := range all {
		if slices.Contains(unsupported, f.Name) {
			return nil, fmt.Errorf("the field %s", f.Name)
		}
	}
	var input []json.RawMessage
	if err := json.Unmarshal(all.Get("input"), &input); err != nil {
		return nil, err
	}
	var first struct {
		Type, Role string
		Tools      json.RawMessage
	}
	if len(input) == 0 || json.Unmarshal(input[0], &first) != nil {
		return nil, errors.New("no input")
	}
	switch has := first.Type == "additional_tools" && first.Role == "developer"; {
	case has == o.NoTools:
		return nil, fmt.Errorf("tools at the front of the input: %v", has)
	case !has:
		return body, nil
	}
	rest, err := orderedjson.Encode(input[1:])
	if err != nil {
		return nil, err
	}
	anew := orderedjson.Object{}
	for _, f := range all.With("input", rest) {
		if f.Name == "input" {
			anew = append(anew, orderedjson.Field{Name: "tools", Value: first.Tools})
		}
		anew = append(anew, f)
	}
	return orderedjson.Encode(anew)
}
