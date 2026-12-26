package mcp

import (
	"context"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

// AuthServerMeta describes an authorization server. Keep the SDK's JSON
// fields for metadata read from a URL supplied by the user too.
type AuthServerMeta oauthex.AuthServerMeta

// ProtectedResourceMetadata says where to sign in to a tool server.
type ProtectedResourceMetadata oauthex.ProtectedResourceMetadata

// AuthServerMetadata discovers an issuer's metadata using the sign-in client.
func AuthServerMetadata(ctx context.Context, issuer string, client *http.Client) (*AuthServerMeta, error) {
	meta, err := auth.GetAuthServerMetadata(ctx, issuer, client)
	return (*AuthServerMeta)(meta), err
}

// Bearer gives the parameters of the challenge for a token.
func Bearer(headers []string) map[string]string {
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
