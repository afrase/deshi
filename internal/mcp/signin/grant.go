package signin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// grant is what an authorization server has allowed for one tool server. The key
// store has it as JSON.
type grant struct {
	Issuer    string `json:"issuer"`
	TokenURL  string `json:"token_url"`
	RevokeURL string `json:"revoke_url,omitempty"`
	Resource  string `json:"resource"`
	Client    client `json:"client"`

	Access  string    `json:"access,omitempty"` // "" if the user has to sign in again
	Refresh string    `json:"refresh,omitempty"`
	Due     time.Time `json:"due,omitzero"` // when to get the next one; zero if nobody knows
	Scopes  []string  `json:"scopes,omitempty"`

	// Wants are scopes that the server has asked for since.
	Wants []string `json:"wants,omitempty"`
	// Doubtful says that the server may not know the client any more.
	Doubtful bool `json:"doubtful,omitempty"`
}

// read gives an empty grant for what can't be read, as after a newer version.
func read(kept []byte) grant {
	var g grant
	if json.Unmarshal(kept, &g) != nil {
		return grant{}
	}
	return g
}

const (
	margin     = time.Minute // before a token runs out
	maxSeconds = 10 * 365 * 24 * 3600
)

// tokens asks for a token and puts it into the grant. A refresh token that isn't
// replaced stays.
func (a *agent) tokens(ctx context.Context, g *grant, form url.Values) error {
	form.Set("resource", g.Resource)
	var got struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		// Not every server writes these as it should. Nor are they worth the tokens
		// beside them, which it gives only once.
		Type    any `json:"token_type"`
		Expires any `json:"expires_in"`
		Scope   any `json:"scope"`
	}
	asked := time.Now()
	if err := a.post(ctx, g.TokenURL, g.Client, form, &got); err != nil {
		return err
	}
	kind, _ := got.Type.(string)
	if got.Access == "" || kind != "" && !strings.EqualFold(kind, "Bearer") || !fits(got.Access) {
		return errNotJSON
	}
	g.Access, g.Due = got.Access, time.Time{}
	if got.Refresh != "" {
		g.Refresh = got.Refresh
	}
	if scopes := scopesIn(wordsIn(got.Scope)); len(scopes) > 0 {
		g.Scopes = scopes
	}
	if seconds := numberIn(got.Expires); seconds > 0 {
		lasts := time.Duration(min(seconds, maxSeconds) * float64(time.Second))
		// By the clock on the wall: the other one stands while the computer sleeps.
		g.Due = asked.Add(lasts - min(margin, lasts/4)).Round(0).UTC()
	}
	return nil
}

// numberIn reads a number that may be written as a text. 0 is for anything else.
func numberIn(field any) float64 {
	switch v := field.(type) {
	case float64:
		return v
	case string:
		n, _ := strconv.ParseFloat(v, 64)
		return n
	}
	return 0
}

// wordsIn reads words with spaces between that may be written as a list.
func wordsIn(field any) string {
	switch v := field.(type) {
	case string:
		return v
	case []any:
		var words []string
		for _, item := range v {
			if word, ok := item.(string); ok {
				words = append(words, word)
			}
		}
		return strings.Join(words, " ")
	}
	return ""
}

// fits says whether a token can stand in a header.
func fits(token string) bool {
	return !strings.ContainsFunc(token, func(r rune) bool { return r <= ' ' || r > '~' })
}

func (g grant) isDue() bool { return !g.Due.IsZero() && !time.Now().Round(0).Before(g.Due) }

// noMore are the codes that say that a refresh token is good for nothing any
// more. The last three are in no standard, but in use.
var noMore = []string{
	"invalid_grant", "invalid_client", "unauthorized_client", "invalid_scope", "invalid_target", "unsupported_grant_type", "invalid_request",
	"bad_refresh_token", "invalid_token", "expired_token",
}

// refused says whether an error of tokens means that. A server that is busy or
// broken doesn't say so, nor does something else that answers in its place, as a
// proxy with a 401 of its own.
func refused(err error) bool {
	no, ok := errors.AsType[*refusal](err)
	return ok && slices.Contains(noMore, no.code) && no.status < http.StatusInternalServerError && no.status != http.StatusTooManyRequests
}

// unknown says whether it is the client that the server doesn't take.
func unknown(err error) bool {
	no, ok := errors.AsType[*refusal](err)
	return ok && (no.code == "invalid_client" || no.code == "unauthorized_client")
}

// revoke tells the server that a grant is over. With the refresh token the access
// token should end too, but not every server sees to that.
func (a *agent) revoke(ctx context.Context, g grant) error {
	if g.RevokeURL == "" {
		return nil
	}
	var bad []error
	for _, token := range [][2]string{{"refresh_token", g.Refresh}, {"access_token", g.Access}} {
		if token[1] == "" {
			continue
		}
		bad = append(bad, a.post(ctx, g.RevokeURL, g.Client, url.Values{"token": {token[1]}, "token_type_hint": {token[0]}}, nil))
	}
	return errors.Join(bad...)
}
