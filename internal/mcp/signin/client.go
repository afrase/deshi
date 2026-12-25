package signin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

// client is what the authorization server knows this program as.
type client struct {
	ID       string    `json:"id"`
	Secret   string    `json:"secret,omitempty"`
	Method   string    `json:"method"` // how it says who it is
	Until    time.Time `json:"until,omitzero"`
	Redirect string    `json:"redirect"`          // where the browser comes back to
	ByHand   bool      `json:"by_hand,omitempty"` // the user has registered it
}

// The ways to say who one is.
const (
	byNothing = "none"
	byBody    = "client_secret_post"
	byHeader  = "client_secret_basic"
)

// client gives the one to sign in with, and the door that its browser comes back
// to. One that the user has registered comes first, then the one from before.
//
// The server may want the very port that it was told, so the one from before
// needs that again.
func (a *agent) client(ctx context.Context, s Server, meta *oauthex.AuthServerMeta, old grant, scopes []string) (client, *door, error) {
	if s.ClientID != "" {
		d, err := newDoor(ctx, s.Port)
		if err != nil {
			return client{}, nil, err
		}
		c := client{ID: s.ClientID, Secret: s.ClientSecret, Method: byNothing, Redirect: d.address(), ByHand: true}
		if c.Secret != "" {
			c.Method = withSecret(meta)
		}
		return c, d, nil
	}
	if before := old.Client; before.ID != "" && !before.ByHand && !old.Doubtful && old.Issuer == meta.Issuer &&
		(before.Until.IsZero() || time.Now().Before(before.Until)) {
		if port := portIn(before.Redirect); s.Port == 0 || s.Port == port {
			if d, err := newDoor(ctx, port); err == nil {
				return before, d, nil
			}
		}
	}
	d, err := newDoor(ctx, s.Port)
	if err != nil {
		return client{}, nil, err
	}
	c, err := a.register(ctx, meta, d.address(), scopes)
	if err != nil {
		d.close() //nolint:contextcheck // it closes also if ctx is over
		return client{}, nil, err
	}
	return c, d, nil
}

func portIn(address string) int {
	u, err := url.Parse(address)
	if err != nil {
		return 0
	}
	port, _ := strconv.Atoi(u.Port()) // 0 is for any
	return port
}

// withSecret picks how a client with a secret says who it is.
func withSecret(meta *oauthex.AuthServerMeta) string {
	if slices.Contains(meta.TokenEndpointAuthMethodsSupported, byBody) {
		return byBody
	}
	return byHeader // which is meant if nothing is said
}

// register makes this program known to the authorization server.
func (a *agent) register(ctx context.Context, meta *oauthex.AuthServerMeta, redirect string, scopes []string) (client, error) {
	host := hostOf(meta.Issuer)
	if meta.RegistrationEndpoint == "" {
		return client{}, fmt.Errorf(`%s registers no programs by itself. Register one there, with http://localhost:PORT%s to come back to, and put it into the server's entry: "oauth": {"clientId": "...", "callbackPort": PORT}`, host, callbackPath)
	}
	asked := byNothing // whoever has this program could read a secret in it
	if methods := meta.TokenEndpointAuthMethodsSupported; len(methods) > 0 && !slices.Contains(methods, byNothing) {
		asked = withSecret(meta)
	}
	about := map[string]any{
		"client_name": "deshi", "redirect_uris": []string{redirect}, "application_type": "native",
		"grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"},
		"token_endpoint_auth_method": asked,
	}
	if len(scopes) > 0 {
		about["scope"] = strings.Join(scopes, " ")
	}
	body, err := json.Marshal(about)
	if err != nil {
		return client{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, meta.RegistrationEndpoint, bytes.NewReader(body))
	if err != nil {
		return client{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	var got struct {
		ID     string      `json:"client_id"`
		Secret string      `json:"client_secret"`
		Until  json.Number `json:"client_secret_expires_at"`
		Method string      `json:"token_endpoint_auth_method"`
	}
	if err := a.ask(req, &got); err != nil {
		return client{}, fmt.Errorf("%s did not register this program: %w", host, err)
	}
	if got.ID == "" {
		return client{}, fmt.Errorf("%s did not register this program: %w", host, errNotJSON)
	}
	c := client{ID: got.ID, Secret: got.Secret, Method: got.Method, Redirect: redirect}
	switch {
	case c.Secret == "":
		c.Method = byNothing
	case c.Method != byBody && c.Method != byHeader:
		c.Method = withSecret(meta)
	}
	if seconds, err := got.Until.Float64(); err == nil && seconds > 0 && c.Secret != "" {
		c.Until = time.Unix(int64(seconds), 0).UTC()
	}
	return c, nil
}

// post sends a form to the authorization server, and says there who sends it.
func (a *agent) post(ctx context.Context, address string, c client, form url.Values, into any) error {
	if c.Method != byHeader { // saying it twice is an error
		form.Set("client_id", c.ID)
	}
	if c.Method == byBody {
		form.Set("client_secret", c.Secret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, strings.NewReader(form.Encode()))
	if err != nil {
		return errors.New("the address can't be read")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if c.Method == byHeader {
		req.SetBasicAuth(url.QueryEscape(c.ID), url.QueryEscape(c.Secret))
	}
	return a.ask(req, into)
}
