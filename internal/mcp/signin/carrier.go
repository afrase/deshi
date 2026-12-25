package signin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/afrase/deshi/internal/keys"
	"github.com/afrase/deshi/internal/mcp"
)

// Wrap puts the token on each request, for mcp.Config. No browser is ever opened
// here: if the user has to sign in the server's 401 comes through.
func (a *Account) Wrap(next http.RoundTripper) http.RoundTripper { return &carrier{a, next} }

type carrier struct {
	account *Account
	next    http.RoundTripper
}

// RoundTrip sends a request once more if the server didn't take the token and
// there is a newer one. That is allowed since a 401 says that nothing was done.
func (c *carrier) RoundTrip(req *http.Request) (*http.Response, error) {
	a, ctx := c.account, req.Context()
	if !a.goesTo(req.URL) {
		return c.next.RoundTrip(req)
	}
	token := a.now().Access
	var trouble error
	if g := a.now(); g.Access != "" && g.Refresh != "" && g.isDue() {
		var newer renewed
		if newer, trouble = a.renew(ctx, token); trouble == nil {
			token = newer.token
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	resp, err := c.send(req, token)
	// Twice at most: the token that another program has got may be old too.
	for fresh := false; err == nil && resp.StatusCode == http.StatusUnauthorized && !fresh; {
		var newer renewed
		if trouble == nil {
			newer, trouble = a.renew(ctx, token)
		}
		if trouble != nil {
			_ = resp.Body.Close()
			return nil, &mcp.UndoneError{Err: fmt.Errorf("the sign-in could not be renewed: %w", trouble)}
		}
		again, ok := repeated(req)
		if newer.token == "" || newer.token == token || !ok {
			return resp, nil
		}
		_, _ = io.CopyN(io.Discard, resp.Body, 4<<10) // so that the connection can be used again
		_ = resp.Body.Close()
		token, fresh = newer.token, newer.fresh
		resp, err = c.send(again, token)
	}
	if err == nil && resp.StatusCode == http.StatusForbidden {
		a.wants(WantsMore(resp.Header.Values("WWW-Authenticate"))) //nolint:contextcheck // it is kept also if the request is over
	}
	return resp, err
}

func (c *carrier) send(req *http.Request, token string) (*http.Response, error) {
	if token != "" {
		req = req.Clone(req.Context())
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return c.next.RoundTrip(req)
}

// repeated gives the same request to be sent again, if its body can be had again.
func repeated(req *http.Request) (*http.Request, bool) {
	again := req.Clone(req.Context())
	if req.Body == nil || req.Body == http.NoBody {
		return again, true
	}
	if req.GetBody == nil {
		return nil, false
	}
	body, err := req.GetBody()
	again.Body = body
	return again, err == nil
}

// renewed is a token to use in place of one that is no good. "" means that the
// user has to sign in.
type renewed struct {
	token string
	fresh bool // the server has given it just now
}

var errEnding = errors.New("the program is about to end")

// renew gives a token in place of used. It goes on if ctx ends, since a server
// takes a refresh token only once: what it answers must not get lost.
func (a *Account) renew(ctx context.Context, used string) (renewed, error) {
	type result struct {
		renewed

		err error
	}
	done := make(chan result, 1)
	running := a.host.Run(func() { //nolint:contextcheck // that is what it is for
		r := result{err: errors.New("a fault in the program")}
		defer func() { done <- r }()
		r.renewed, r.err = a.renewNow(used)
	})
	if !running {
		return renewed{}, errEnding
	}
	select {
	case r := <-done:
		return r.renewed, r.err
	case <-ctx.Done():
		return renewed{}, ctx.Err()
	}
}

func (a *Account) renewNow(used string) (renewed, error) {
	ctx, cancel := context.WithTimeout(context.Background(), renewLimit)
	defer cancel()
	select {
	case a.turn <- struct{}{}:
		defer func() { <-a.turn }()
	case <-ctx.Done():
		return renewed{}, ctx.Err()
	}
	if g := a.now(); g.Access != "" && g.Access != used && !g.isDue() { // another request was faster
		return renewed{token: g.Access}, nil
	}
	if !a.SignedIn() {
		a.take(grant{})
		return renewed{}, nil
	}
	agent, _, err := a.agent()
	if err != nil {
		return renewed{}, err
	}
	fresh := false
	err = a.change(ctx, func(ctx context.Context, now grant) (grant, bool, error) {
		if now.Refresh == "" || now.Access != used && !now.isDue() { // another program was faster
			return now, false, nil
		}
		next, err := agent.refresh(ctx, now)
		fresh = err == nil && next.Access != ""
		return next, true, err
	})
	if errors.Is(err, keys.ErrNotKept) {
		a.warn(err)
		err = nil
	}
	return renewed{token: a.now().Access, fresh: fresh}, err
}

// refresh gets the next token. If the server doesn't take the refresh token any
// more, both are gone from the grant.
func (a *agent) refresh(ctx context.Context, g grant) (grant, error) {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	next := g
	err := a.tokens(ctx, &next, map[string][]string{"grant_type": {"refresh_token"}, "refresh_token": {g.Refresh}})
	if err == nil || !refused(err) {
		return next, err
	}
	next = g
	next.Access, next.Refresh, next.Due = "", "", time.Time{}
	next.Doubtful = next.Doubtful || unknown(err)
	return next, nil
}

// wants keeps the scopes that the server asked for, so that the next sign-in asks
// for them too, also if another program does it.
func (a *Account) wants(scopes []string) {
	known := func(g grant) bool {
		return !slices.ContainsFunc(scopes, func(s string) bool { return !slices.Contains(g.Wants, s) })
	}
	if len(scopes) == 0 || known(a.now()) {
		return
	}
	a.host.Run(func() { //nolint:contextcheck // it is kept also if the request is over
		ctx, cancel := context.WithTimeout(context.Background(), renewLimit)
		defer cancel()
		if !a.SignedIn() {
			return
		}
		a.warn(a.change(ctx, func(_ context.Context, now grant) (grant, bool, error) {
			if now.Access == "" || known(now) {
				return now, false, nil
			}
			now.Wants = union(now.Wants, scopes)
			return now, true, nil
		}))
	})
}
