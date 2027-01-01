package chatgpt

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/afrase/deshi/internal/api"
)

// What OpenAI documents of its sign-in server.
const (
	issuer       = "https://auth.openai.com"
	authorizeURL = issuer + "/api/accounts/authorize"
	tokenURL     = issuer + "/api/accounts/oauth/token"
	discoveryURL = issuer + "/.well-known/openid-configuration"

	planScope = "chatgpt.tokens.use.direct"
	scopes    = "openid profile email offline_access resource.invoke " + planScope
)

const (
	patience = 30 * time.Second // for one request
	farewell = 10 * time.Second // for a sign-out
	maxBody  = 1 << 20
	maxWords = 300
)

// refusal is an answer of the sign-in server that is an error.
type refusal struct {
	status      int
	code, words string
}

func (r *refusal) Error() string {
	text := fmt.Sprintf("OpenAI's sign-in answered with HTTP %d", r.status)
	if said := strings.TrimPrefix(r.code+": "+r.words, ": "); strings.Trim(said, ": ") != "" {
		text += ": " + strings.TrimSuffix(said, ": ")
	}
	return text
}

// noMore are the codes that say that a refresh token is good for nothing any more.
var noMore = []string{
	"invalid_grant", "invalid_refresh_token", "token_expired", "refresh_token_expired", "refresh_token_invalidated", "refresh_token_reused",
	"invalid_client", "unauthorized_client",
}

// isOver says whether a refresh failed for good. A server that is busy or broken
// doesn't say so, nor does something else that answers in its place, as a proxy.
func isOver(err error) bool {
	no, ok := errors.AsType[*refusal](err)
	return errors.Is(err, ErrNoPlan) || ok && slices.Contains(noMore, no.code) && no.status < http.StatusInternalServerError
}

func isUnknownClient(err error) bool {
	no, ok := errors.AsType[*refusal](err)
	return ok && (no.code == "invalid_client" || no.code == "unauthorized_client")
}

// unreachable is an error that may pass, as a chat's request gives it.
func unreachable(err error) error {
	kind := api.Unreachable
	if no, ok := errors.AsType[*refusal](err); ok {
		if kind = api.Refused; no.status >= http.StatusInternalServerError || no.status == http.StatusTooManyRequests {
			kind = api.Overloaded
		}
	}
	return &api.Error{Kind: kind, Message: "the ChatGPT sign-in could not be renewed: " + err.Error()}
}

// ask sends a request and reads the answer into into, unless that is nil. An error has
// nothing in it of what was sent: secrets says what that may not be.
func (s *Service) ask(req *http.Request, into any, secrets ...string) error {
	client := http.Client{
		Transport: s.host.HTTP.Transport, Timeout: patience,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "deshi")
	resp, err := client.Do(req)
	if err != nil {
		if wrong, ok := errors.AsType[*url.Error](err); ok {
			err = wrong.Err // its own words have the whole address
		}
		return fmt.Errorf("%s can't be reached: %w", req.URL.Host, cleanError(err, secrets...))
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return fmt.Errorf("the connection to %s broke off: %w", req.URL.Host, cleanError(err, secrets...))
	}
	if resp.StatusCode != http.StatusOK {
		code, words := saidIn(body)
		return &refusal{resp.StatusCode, line(code, secrets...), line(words, secrets...)}
	}
	if into != nil && json.Unmarshal(body, into) != nil { // its own error would quote the answer
		return fmt.Errorf("%s gave an answer that can't be read", req.URL.Host)
	}
	return nil
}

// saidIn reads an error as OAuth has it, or as OpenAI's API does.
func saidIn(body []byte) (code, words string) {
	var said struct {
		Error       json.RawMessage
		Description string `json:"error_description"`
		Message     string
	}
	_ = json.Unmarshal(body, &said) // most pages of errors are no JSON
	var inner struct{ Code, Type, Message string }
	if json.Unmarshal(said.Error, &code) != nil {
		_ = json.Unmarshal(said.Error, &inner)
	}
	return cmp.Or(code, inner.Code, inner.Type), cmp.Or(said.Description, inner.Message, said.Message)
}

// line makes one short line of what a server says, without the secrets. They go once
// nothing unseen can split them any more, and before the cut could leave a part of one.
func line(text string, secrets ...string) string {
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && !unicode.IsSpace(r) || unicode.Is(unicode.Cf, r) { // Cf can turn the order of a text around
			return -1
		}
		return r
	}, strings.ToValidUTF8(text, ""))
	text = clean(strings.Join(strings.Fields(text), " "), secrets...)
	if len(text) > maxWords {
		text = strings.ToValidUTF8(text[:maxWords], "") + "..."
	}
	return text
}

func (s *Service) post(ctx context.Context, address string, form map[string]string, into any) error {
	values, secrets := url.Values{}, []string{}
	for name, value := range form {
		values.Set(name, value)
		switch name {
		case "code", "code_verifier", "refresh_token", "token":
			secrets = append(secrets, value, url.QueryEscape(value)) // as the form has it
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, strings.NewReader(values.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return s.ask(req, into, secrets...)
}

// answer is what the token endpoint gives.
type answer struct {
	Access  string  `json:"access_token"`
	Refresh string  `json:"refresh_token"`
	ID      string  `json:"id_token"`
	Type    string  `json:"token_type"`
	Expires float64 `json:"expires_in"`
	Scope   string  `json:"scope"`

	scopes []string
	due    time.Time
}

// tokens asks for some, with a code or a refresh token.
func (s *Service) tokens(ctx context.Context, client string, form map[string]string) (answer, error) {
	form["client_id"], form["resource"] = client, Address
	var got answer
	asked := time.Now()
	if err := s.post(ctx, tokenURL, form, &got); err != nil {
		return answer{}, err
	}
	odd := func(r rune) bool { return r <= ' ' || r > '~' } // it would not fit into a header
	if got.Access == "" || !strings.EqualFold(got.Type, "Bearer") || strings.ContainsFunc(got.Access, odd) {
		return answer{}, errors.New("OpenAI gave an answer without a token that can be used")
	}
	lasts := time.Hour // as documented, if the answer doesn't say
	if got.Expires > 0 {
		lasts = time.Duration(min(got.Expires, 30*24*3600) * float64(time.Second))
	}
	got.due = asked.Add(lasts - min(margin, lasts/4)).Round(0).UTC()
	got.scopes = strings.Fields(got.Scope)
	return got, nil
}

// discovery is where the sign-in server says what isn't in the documentation.
type discovery struct {
	Issuer string
	Keys   string `json:"jwks_uri"`
	Revoke string `json:"revocation_endpoint"`
}

func (s *Service) discover(ctx context.Context) (discovery, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, discoveryURL, http.NoBody)
	if err != nil {
		return discovery{}, err
	}
	var d discovery
	if err := s.ask(req, &d); err != nil {
		return discovery{}, err
	}
	for _, address := range []string{d.Keys, d.Revoke} {
		if !strings.HasPrefix(address, issuer+"/") {
			return discovery{}, errors.New("OpenAI's sign-in names an address that is not its own")
		}
	}
	if d.Issuer != issuer {
		return discovery{}, errors.New("OpenAI's sign-in calls itself something else")
	}
	return d, nil
}

// revoke takes the refresh token back, and the whole sign-in with it.
func (s *Service) revoke(ctx context.Context, g grant) error {
	ctx, cancel := context.WithTimeout(ctx, farewell)
	defer cancel()
	d, err := s.discover(ctx)
	if err != nil {
		return err
	}
	form := map[string]string{"token": g.Refresh, "token_type_hint": "refresh_token", "client_id": g.Client}
	for pause := 300 * time.Millisecond; ; pause *= 3 {
		err = s.post(ctx, d.Revoke, form, nil)
		if no, ok := errors.AsType[*refusal](err); err == nil || ok && no.status < http.StatusInternalServerError || pause > time.Second {
			return err
		}
		select {
		case <-time.After(pause):
		case <-ctx.Done():
			return err
		}
	}
}
