// Package signin lets the user sign in to a tool server over HTTP, as the
// authorization of the Model Context Protocol says it: OAuth 2.1 with a browser,
// PKCE and a token that is only for that server. It keeps what comes of it in the
// system's key store, and puts it on the requests.
//
// Of the SDK it uses what reads the challenge and the metadata. The SDK's own
// handler for all of it can't keep a client that was registered, refreshes
// without saying for which server, and sends a code or a refresh token a second
// time in another form if the first one is refused, which some servers take for
// a theft.
package signin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Server is a tool server as a sign-in needs it. All its values are filled in.
type Server struct {
	URL     string
	Headers map[string]string // for all requests to its own address, as a gateway before it may want one

	// What the user says of the sign-in. Each may be empty.
	ClientID, ClientSecret string
	Port                   int
	MetadataURL            string
	Scopes                 []string

	Secrets []string // of its entry, which no text may show

	// Challenge has the WWW-Authenticate headers with which it refused somebody
	// without a token.
	Challenge []string
}

// limit is how long the user has in the browser. Changed by tests only.
var limit = 5 * time.Minute

// signIn has the user sign in, and gives what the server allows then. old is what
// there was before: its client is used again if it still can be. After an error it
// comes back, and says if that client may be the reason.
//
// The address for the browser goes to open, which may return before or after the
// user is done.
func signIn(ctx context.Context, a *agent, s Server, old grant, open func(address string) error) (grant, error) {
	p, err := a.discover(ctx, s)
	if err != nil {
		return old, err
	}
	meta := p.server
	if s.ClientID != "" && s.ClientID == old.Client.ID && old.Issuer != "" && old.Issuer != meta.Issuer {
		// A client is known to one authorization server, and so is its secret.
		return old, fmt.Errorf("it wants the sign-in at %s now, and the client in its entry was used at %s before: sign out first if that is right", hostOf(meta.Issuer), hostOf(old.Issuer))
	}
	scopes := p.scopes
	if len(s.Scopes) == 0 && len(old.Wants) > 0 { // else the user would lose what was allowed before
		scopes = union(scopes, old.Scopes, old.Wants)
	}
	if slices.Contains(meta.ScopesSupported, offline) {
		scopes = union(scopes, []string{offline})
	}

	used, d, err := a.client(ctx, s, meta, old, scopes)
	if err != nil {
		return old, err
	}
	defer d.close() //nolint:contextcheck // it closes also if ctx is over
	verifier := rand.Text() + rand.Text()
	address, err := addressFor(meta.AuthorizationEndpoint, used, p.resource, scopes, d.state, verifier)
	if err != nil {
		return old, err
	}
	came, err := d.wait(ctx, address, open)
	if err != nil {
		// Most servers show an unknown client an error and never come back.
		old.Doubtful = used.ID == old.Client.ID
		return old, err
	}
	switch {
	case came.issuer != "" && came.issuer != meta.Issuer, came.issuer == "" && meta.AuthorizationResponseIssParameterSupported:
		// Then nothing that it says may be used or shown.
		return old, errors.New("the answer in the browser is not from the server that was asked")
	case came.problem != "":
		old.Doubtful = used.ID == old.Client.ID && came.problem != "access_denied"
		return old, fmt.Errorf("%s refused it: %s", hostOf(meta.Issuer), a.words(came.problem, came.description))
	case came.code == "":
		return old, fmt.Errorf("%s sent the browser back without a code", hostOf(meta.Issuer))
	}
	got := grant{
		Issuer: meta.Issuer, TokenURL: meta.TokenEndpoint, RevokeURL: meta.RevocationEndpoint,
		Resource: p.resource, Client: used, Scopes: scopes,
	}
	a.hidden = append(a.hidden, came.code, verifier, used.Secret)
	err = a.tokens(ctx, &got, url.Values{
		"grant_type": {"authorization_code"}, "code": {came.code}, "redirect_uri": {used.Redirect}, "code_verifier": {verifier},
	})
	if err != nil {
		old.Doubtful = used.ID == old.Client.ID
		return old, fmt.Errorf("the sign-in worked in the browser, but %s gave no token: %w", hostOf(got.TokenURL), err)
	}
	return got, nil
}

// offline is the scope for a refresh token where that needs one.
const offline = "offline_access"

// addressFor is where the browser goes. It has nothing secret in it: of the
// verifier only the hash.
func addressFor(endpoint string, c client, resource string, scopes []string, state, verifier string) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", errors.New("its address for the browser can't be read")
	}
	sum := sha256.Sum256([]byte(verifier))
	q := u.Query() // it may have some
	for name, value := range map[string]string{
		"response_type": "code", "client_id": c.ID, "redirect_uri": c.Redirect, "state": state, "resource": resource,
		"code_challenge": base64.RawURLEncoding.EncodeToString(sum[:]), "code_challenge_method": "S256",
	} {
		q.Set(name, value)
	}
	if len(scopes) > 0 {
		q.Set("scope", strings.Join(scopes, " "))
	}
	if slices.Contains(scopes, offline) {
		q.Set("prompt", "consent") // OpenID Connect gives no refresh token without
	}
	u.RawQuery, u.Fragment = q.Encode(), ""
	return u.String(), nil
}

// union gives all of them once, in their order.
func union(lists ...[]string) []string {
	var all []string
	for _, list := range lists {
		for _, one := range list {
			if !slices.Contains(all, one) {
				all = append(all, one)
			}
		}
	}
	return all
}

// hostOf says where something is, without its path, for an error.
func hostOf(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return "the server"
	}
	return u.Host
}
