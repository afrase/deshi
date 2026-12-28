package chatgpt

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"time"
)

// leeway is how wrong a clock may be.
const leeway = 5 * time.Minute

// identity is what an ID token says of the user.
type identity struct {
	Subject string `json:"sub"`
	Email   string `json:"email"`
}

type claims struct {
	identity

	Issuer   string          `json:"iss"`
	Audience json.RawMessage `json:"aud"` // a text or a list
	Party    string          `json:"azp"`
	Nonce    string          `json:"nonce"`
	Expires  float64         `json:"exp"`
}

var errIdentity = errors.New("OpenAI's word on the account is not valid")

// identify checks an ID token of this very sign-in, and gives who it names.
func (s *Service) identify(ctx context.Context, token, client, nonce string) (identity, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return identity{}, errIdentity
	}
	var head struct{ Alg, Kid string }
	var said claims
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !part(parts[0], &head) || !part(parts[1], &said) || head.Alg != "RS256" {
		return identity{}, errIdentity
	}
	key, err := s.signer(ctx, head.Kid)
	if err != nil {
		return identity{}, err
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], signature) != nil {
		return identity{}, errIdentity
	}
	audience := []string{""}
	if json.Unmarshal(said.Audience, &audience[0]) != nil {
		audience = nil
		if json.Unmarshal(said.Audience, &audience) != nil { // which may have read a part
			return identity{}, errIdentity
		}
	}
	switch {
	case said.Issuer != issuer, said.Subject == "", said.Nonce != nonce,
		!slices.Contains(audience, client), said.Party != "" && said.Party != client, len(audience) > 1 && said.Party == "",
		time.Now().Add(-leeway).After(time.Unix(int64(said.Expires), 0)):
		return identity{}, errIdentity
	}
	return said.identity, nil
}

func part(text string, into any) bool {
	data, err := base64.RawURLEncoding.DecodeString(text)
	return err == nil && json.Unmarshal(data, into) == nil
}

// signer gets the key that OpenAI signs with under that id.
func (s *Service) signer(ctx context.Context, id string) (*rsa.PublicKey, error) {
	d, err := s.discover(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.Keys, http.NoBody)
	if err != nil {
		return nil, err
	}
	var all struct {
		Keys []struct{ Kty, Kid, N, E string }
	}
	if err := s.ask(req, &all); err != nil {
		return nil, err
	}
	for _, k := range all.Keys {
		n, nErr := base64.RawURLEncoding.DecodeString(k.N)
		e, eErr := base64.RawURLEncoding.DecodeString(k.E)
		if k.Kid == id && k.Kty == "RSA" && nErr == nil && eErr == nil && len(e) > 0 && len(e) < 4 {
			return &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}, nil
		}
	}
	return nil, errors.New("OpenAI doesn't list the key that it signed with")
}
