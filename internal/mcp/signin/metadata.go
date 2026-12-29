package signin

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// Only the fields used by the sign-in. Both discovery and an explicit
// metadata URL go through checkMeta before any endpoint is used.
type authMetadata struct {
	Issuer                                     string   `json:"issuer"`
	AuthorizationEndpoint                      string   `json:"authorization_endpoint"`
	TokenEndpoint                              string   `json:"token_endpoint"`
	RegistrationEndpoint                       string   `json:"registration_endpoint"`
	RevocationEndpoint                         string   `json:"revocation_endpoint"`
	ScopesSupported                            []string `json:"scopes_supported"`
	CodeChallengeMethodsSupported              []string `json:"code_challenge_methods_supported"`
	TokenEndpointAuthMethodsSupported          []string `json:"token_endpoint_auth_methods_supported"`
	AuthorizationResponseIssParameterSupported bool     `json:"authorization_response_iss_parameter_supported"`
}

type resourceMetadata struct {
	Resource             string   `json:"resource"`
	AuthorizationServers []string `json:"authorization_servers"`
	ScopesSupported      []string `json:"scopes_supported"`
}

// metadata tries RFC 8414 first, then both OpenID discovery paths. Only
// a missing document is a reason to try another one, not an issuer mismatch.
func (a *agent) metadata(ctx context.Context, issuer string) (*authMetadata, error) {
	if err := a.safe(issuer); err != nil {
		return nil, err
	}
	u, err := url.Parse(issuer)
	if err != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, errors.New("invalid issuer address")
	}
	base := origin(u)
	path := strings.TrimSuffix(u.EscapedPath(), "/")
	const oidc = "/.well-known/openid-configuration"
	addresses := []string{base + "/.well-known/oauth-authorization-server" + path, base + oidc + path}
	if path != "" {
		addresses = append(addresses, base+path+oidc)
	}
	for _, address := range addresses {
		var meta authMetadata
		err := a.get(ctx, address, &meta)
		if no, ok := errors.AsType[*refusal](err); ok && no.status >= http.StatusBadRequest && no.status < http.StatusInternalServerError {
			continue
		}
		if err != nil {
			return nil, err
		}
		if strings.TrimSuffix(meta.Issuer, "/") != strings.TrimSuffix(issuer, "/") {
			return nil, errors.New("the metadata names another issuer")
		}
		return &meta, nil
	}
	return nil, nil //nolint:nilnil // no metadata at any of the discovery URLs
}
