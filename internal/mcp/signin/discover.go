package signin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

// place is where to sign in, and for what.
type place struct {
	resource string // the name of the tool server there
	scopes   []string
	server   *oauthex.AuthServerMeta
}

// ErrNone means that a server has nothing to sign in to.
var ErrNone = errors.New("it offers no sign-in")

// discover finds the authorization server of a tool server. It asks the tool
// server first, as the protocol wants it. An older one doesn't know that, and is
// its own authorization server then.
func (a *agent) discover(ctx context.Context, s Server) (place, error) {
	challenge := bearer(s.Challenge)
	about, err := a.resource(ctx, challenge["resource_metadata"])
	if err != nil && s.MetadataURL == "" {
		return place{}, err
	}
	p := place{resource: about.Resource, scopes: scopesIn(challenge["scope"])}
	if p.resource == "" {
		// Without the query, where a key may be: the browser gets to see it.
		p.resource = strings.TrimSuffix(origin(a.server)+a.server.EscapedPath(), "/")
	}
	if len(p.scopes) == 0 {
		p.scopes = about.ScopesSupported
	}

	if s.MetadataURL != "" {
		if p.server, err = a.given(ctx, s.MetadataURL); err != nil {
			return place{}, err
		}
		if len(p.server.ScopesSupported) > 0 {
			p.scopes = p.server.ScopesSupported
		}
	} else if p.server, err = a.find(ctx, about); err != nil {
		return place{}, err
	}
	if len(s.Scopes) > 0 {
		p.scopes = s.Scopes
	}
	p.scopes = slices.Clone(p.scopes)
	return p, a.checkMeta(p.server)
}

// find gets the metadata of the authorization server that a tool server names.
func (a *agent) find(ctx context.Context, about oauthex.ProtectedResourceMetadata) (*oauthex.AuthServerMeta, error) {
	issuer := origin(a.server)
	if len(about.AuthorizationServers) > 0 {
		issuer = about.AuthorizationServers[0]
	}
	if err := a.safe(issuer); err != nil {
		return nil, fmt.Errorf("the address of its authorization server can't be used: %w", err)
	}
	meta, err := auth.GetAuthServerMetadata(ctx, issuer, a.http)
	switch {
	case err != nil && len(about.AuthorizationServers) == 0, err == nil && meta == nil && len(about.AuthorizationServers) == 0:
		return nil, ErrNone
	case err != nil:
		return nil, fmt.Errorf("%s doesn't say how to sign in: %s", hostOf(issuer), a.words("", err.Error()))
	case meta == nil:
		return nil, fmt.Errorf("%s doesn't say how to sign in: it has no metadata", hostOf(issuer))
	}
	return meta, nil
}

// given gets the metadata that the user names. Whoever does that may lead around
// a server whose own word is wrong, so its issuer isn't compared with anything.
func (a *agent) given(ctx context.Context, address string) (*oauthex.AuthServerMeta, error) {
	if err := a.safe(address); err != nil {
		return nil, fmt.Errorf("the authServerMetadataUrl in its entry can't be used: %w", err)
	}
	var meta oauthex.AuthServerMeta
	if err := a.get(ctx, address, &meta); err != nil {
		return nil, fmt.Errorf("the authServerMetadataUrl in its entry leads nowhere: %w", err)
	}
	return &meta, nil
}

func (a *agent) get(ctx context.Context, address string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, http.NoBody)
	if err != nil {
		return errors.New("the address can't be read")
	}
	return a.ask(req, into)
}

// checkMeta looks at all that is used later. Without the word of the server that
// it knows PKCE nobody may go on, since one that doesn't would not say so.
func (a *agent) checkMeta(meta *oauthex.AuthServerMeta) error {
	host := hostOf(meta.Issuer)
	switch {
	case meta.Issuer == "" || meta.AuthorizationEndpoint == "" || meta.TokenEndpoint == "":
		return errors.New("its authorization server leaves out in its metadata where to sign in")
	case !slices.Contains(meta.CodeChallengeMethodsSupported, "S256"):
		return fmt.Errorf("%s doesn't say that it knows PKCE with S256, and without that a sign-in is not safe", host)
	}
	for _, address := range []string{meta.AuthorizationEndpoint, meta.TokenEndpoint, meta.RegistrationEndpoint} {
		if address == "" {
			continue
		}
		if err := a.safe(address); err != nil {
			return fmt.Errorf("%s names an address that can't be used: %w", host, err)
		}
	}
	if a.safe(meta.RevocationEndpoint) != nil {
		meta.RevocationEndpoint = "" // it is only there to be polite
	}
	return nil
}

// resource asks the tool server who lets people in. It gives nothing if the
// server doesn't say.
func (a *agent) resource(ctx context.Context, named string) (oauthex.ProtectedResourceMetadata, error) {
	const wellKnown = "/.well-known/oauth-protected-resource"
	var addresses []string
	if named != "" && a.safe(named) == nil {
		addresses = append(addresses, named)
	}
	if path := a.server.EscapedPath(); strings.Trim(path, "/") != "" {
		if a.server.RawQuery != "" {
			path += "?" + a.server.RawQuery
		}
		addresses = append(addresses, origin(a.server)+wellKnown+path)
	}
	addresses = append(addresses, origin(a.server)+wellKnown)
	for _, address := range addresses {
		var about oauthex.ProtectedResourceMetadata
		err := a.get(ctx, address, &about)
		if refused, ok := errors.AsType[*refusal](err); ok && refused.status < 500 || errors.Is(err, errNotJSON) || err == nil && about.Resource == "" {
			continue // it isn't there, and some have a page for people everywhere
		}
		if err != nil {
			return oauthex.ProtectedResourceMetadata{}, fmt.Errorf("it doesn't say where to sign in: %w", err)
		}
		if !a.covers(about.Resource) {
			return oauthex.ProtectedResourceMetadata{}, errors.New("what it says of its sign-in is meant for another address")
		}
		return about, nil
	}
	return oauthex.ProtectedResourceMetadata{}, nil
}

// covers says whether a resource is the tool server, or all of its address or of
// a folder in it. RFC 9728 wants the very same text, but many servers name only
// their host, as the example in the protocol's own text does. What matters holds
// for those too: no server gets a token that is good for another.
func (a *agent) covers(resource string) bool {
	u, err := url.Parse(resource)
	if err != nil || !sameOrigin(u, a.server) || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	folder := strings.TrimSuffix(u.EscapedPath(), "/") + "/"
	return strings.HasPrefix(strings.TrimSuffix(a.server.EscapedPath(), "/")+"/", folder)
}

// bearer gives the parameters of the challenge for a token.
func bearer(headers []string) map[string]string {
	all, err := oauthex.ParseWWWAuthenticate(headers)
	if err != nil {
		return nil
	}
	for _, c := range all {
		if c.Scheme == "bearer" {
			return c.Params
		}
	}
	return nil
}

// Offers says whether a server that refused somebody has asked for a token, by the
// headers of its refusal. One that wants a key of its own kind may say nothing.
func Offers(challenge []string) bool { return bearer(challenge) != nil }

// WantsMore gives the scopes that a server asks for on top of those that the
// token has, by the headers of its refusal.
func WantsMore(challenge []string) []string {
	params := bearer(challenge)
	if params["error"] != "insufficient_scope" {
		return nil
	}
	return scopesIn(params["scope"])
}

const (
	maxScopes = 50
	maxScope  = 200 // bytes
)

// scopesIn reads what a server has written, which people get to see. RFC 6749
// says what may be in a scope.
func scopesIn(text string) []string {
	scopes := slices.DeleteFunc(strings.Fields(text), func(s string) bool { return len(s) > maxScope || !fits(s) || strings.ContainsAny(s, `"\`) })
	return scopes[:min(len(scopes), maxScopes)]
}
