package chatgpt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/keys"
	"github.com/afrase/deshi/internal/orderedjson"
)

const (
	// renewLimit is how long a renewal may take: the wait for another program that is at
	// it, the key store and OpenAI.
	renewLimit = 90 * time.Second
	// margin is how long before its end a token is renewed.
	margin = time.Minute
	// remembered is how many access tokens a request may still be out with.
	remembered = 4
)

// account is the sign-in of one connection. All its chats share it.
type account struct {
	service *Service
	name    string        // of the connection
	turn    chan struct{} // holds a word while a request renews the token

	signing atomic.Bool // while the user is in the browser for it

	mu     sync.Mutex
	grant  grant    // as far as this program knows
	unkept bool     // the key store could not take it, so it is known until this program ends
	shown  []string // the last access tokens, the newest at the end
}

// grant is what the key store has of an account, as JSON.
type grant struct {
	SignIn  string    `json:"sign_in"` // as in profile
	Client  string    `json:"client_id"`
	Access  string    `json:"access,omitempty"`
	Refresh string    `json:"refresh,omitempty"` // which is good for one renewal
	Due     time.Time `json:"due,omitzero"`      // when to renew it
}

func readGrant(kept []byte) grant {
	var g grant
	if json.Unmarshal(kept, &g) != nil {
		return grant{}
	}
	return g
}

func encode(v any) (json.RawMessage, error) { return orderedjson.Encode(v) }

// isDue goes by the clock on the wall: the other one stands while the computer sleeps.
func (g grant) isDue() bool { return !time.Now().Round(0).Before(g.Due) }

// keyName can't be that of a key, which has an address after the name. All homes of a
// user share the key store, so the installation is in it: two that used up each other's
// refresh tokens would both be signed out. Whoever calls it has read the book before.
func (a *account) keyName() string {
	a.service.mu.Lock()
	defer a.service.mu.Unlock()
	return a.name + " chatgpt " + a.service.installation
}

func (a *account) now() grant {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.grant
}

func (a *account) take(g grant, unkept bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.grant, a.unkept = g, unkept
	if g.Access != "" && !slices.Contains(a.shown, g.Access) {
		a.shown = append(a.shown, g.Access)
		a.shown = a.shown[max(0, len(a.shown)-remembered):]
	}
}

func (a *account) isUnkept() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.unkept && a.grant.Access != ""
}

// drop forgets the tokens, since the book says that nobody is signed in. It says so too
// of those that only this program has: they stay, and ours is true.
func (a *account) drop() (g grant, ours bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.unkept {
		a.grant = grant{}
	}
	return a.grant, a.grant.Access != ""
}

// current gives the tokens as they are. Another program may have signed in or out
// since the last request, and the book says so.
func (a *account) current(ctx context.Context) (grant, error) {
	if g := a.now(); a.isUnkept() {
		return g, nil
	}
	b, err := a.service.read()
	if err != nil {
		return grant{}, err
	}
	p := b.Accounts[a.name]
	switch g := a.now(); {
	case p.SignIn == "":
		if g, ours := a.drop(); ours {
			return g, nil
		}
		return grant{}, a.signedOut(p)
	case g.SignIn == p.SignIn && g.Access != "":
		return g, nil
	}
	kept, err := a.service.host.Keys.Fresh(ctx, a.keyName())
	switch {
	case ctx.Err() != nil:
		return grant{}, ctx.Err()
	case errors.Is(err, keys.ErrNotFound):
		return grant{}, &api.Error{Kind: api.NoKey, Message: fmt.Sprintf("the ChatGPT sign-in of the connection %q is gone from the system's store: sign in again", a.name)}
	case err != nil:
		return grant{}, &api.Error{Kind: api.KeyStore, Message: err.Error()}
	}
	g := readGrant(kept)
	if g.Access == "" {
		return grant{}, a.signedOut(p)
	}
	a.take(g, false)
	return g, nil
}

func (a *account) signedOut(p profile) error {
	text := fmt.Sprintf("nobody is signed in to ChatGPT for the connection %q: sign in first", a.name)
	if p.NoPlan {
		text = fmt.Sprintf("the sign-in of the connection %q does not allow the use of your ChatGPT plan: sign in again and allow it", a.name)
	}
	return &api.Error{Kind: api.NoKey, Message: text}
}

func (a *account) ended() error {
	return &api.Error{
		Kind: api.KeyRefused, Status: http.StatusUnauthorized,
		Message: fmt.Sprintf("the ChatGPT sign-in of the connection %q has ended or was taken back: sign in again", a.name),
	}
}

// token gives one that is good as far as anybody knows. used is one that OpenAI has
// just refused, or "".
func (a *account) token(ctx context.Context, used string) (string, error) {
	g, err := a.current(ctx)
	if err != nil {
		return "", err
	}
	if g.Access != used && !g.isDue() {
		return g.Access, nil
	}
	err = a.renew(ctx, used)
	if err != nil {
		// It may be renewed a little early, and OpenAI out of reach just then.
		if e, ok := errors.AsType[*api.Error](err); ok && used == "" && e.Kind != api.KeyRefused && time.Now().Round(0).Before(g.Due.Add(margin)) {
			return g.Access, nil
		}
		return "", err
	}
	return a.now().Access, nil
}

// renew goes on if ctx ends: a refresh token is good only once, so what OpenAI
// answers must not get lost.
func (a *account) renew(ctx context.Context, used string) error {
	done := make(chan error, 1)
	running := a.service.host.Run(func() { //nolint:contextcheck // that is what it is for
		err := errors.New("a fault in the program")
		defer func() { done <- err }()
		err = a.renewNow(used)
	})
	if !running {
		return errors.New("the program is about to end")
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a *account) renewNow(used string) error {
	ctx, cancel := context.WithTimeout(context.Background(), renewLimit)
	defer cancel()
	select {
	case a.turn <- struct{}{}:
		defer func() { <-a.turn }()
	case <-ctx.Done():
		return busy()
	}
	if g := a.now(); g.Access != "" && g.Access != used && !g.isDue() { // another request was faster
		return nil
	}
	unlock, err := keys.Lock(ctx, a.service.host.Folder, a.keyName())
	if err == nil {
		defer unlock()
		err = a.exchange(ctx, used)
	}
	if _, ok := errors.AsType[*api.Error](err); ok || err == nil {
		return err
	}
	if ctx.Err() != nil {
		return busy()
	}
	return &api.Error{Kind: api.KeyStore, Message: err.Error()}
}

// exchange does it while no other program has the tokens. Until the lock is let go the
// book has to say what became of them, since the next one may be waiting for it.
func (a *account) exchange(ctx context.Context, used string) error {
	before := a.isUnkept()
	kept, err := a.service.host.Keys.Fresh(ctx, a.keyName())
	if err != nil && !errors.Is(err, keys.ErrNotFound) {
		return err
	}
	b, err := a.service.read()
	if err != nil {
		return err
	}
	next := readGrant(kept)
	switch p := b.Accounts[a.name]; {
	case p.SignIn == "" && !before: // what the store has is spent, or was given back
		a.take(grant{}, false)
		return a.signedOut(p)
	case next.Access == "":
		a.take(grant{}, false)
		return a.ended()
	case next.Refresh == "", next.Access != used && !next.isDue(): // another program was faster
		if !before {
			a.take(next, false)
			return nil
		}
	default:
		if err := a.service.refresh(ctx, &next); isOver(err) {
			a.end(ctx, next, err)
			return a.ended()
		} else if err != nil {
			return unreachable(err)
		}
	}
	raw, err := encode(next)
	if err != nil {
		return err
	}
	err = a.service.host.Keys.Keep(ctx, a.keyName(), raw)
	if err != nil {
		a.service.host.Log.Warn("a new ChatGPT token could not be stored", "connection", a.name, "error", err)
		a.take(next, true) // before the book says that nobody is signed in, or a chat drops them
		a.publish(next, true)
		return nil
	}
	if before {
		a.publish(next, false)
	}
	a.take(next, false)
	return nil
}

// end drops a sign-in that OpenAI takes no more. why is what it said.
func (a *account) end(ctx context.Context, g grant, why error) {
	a.take(grant{}, false)
	err := a.service.changeProfile(a.name, func(p *profile) {
		if p.SignIn == g.SignIn {
			p.SignIn, p.NoPlan = "", errors.Is(why, ErrNoPlan)
		}
		if isUnknownClient(why) {
			p.Client = ""
		}
	})
	if err = errors.Join(err, a.service.host.Keys.Delete(context.WithoutCancel(ctx), a.keyName())); err != nil {
		a.service.host.Log.Warn("that a ChatGPT sign-in has ended could not be kept", "connection", a.name, "error", err)
	}
}

// publish tells other programs whether the tokens are in the key store. If they aren't,
// it still has the ones before, and to use those again would end the sign-in.
func (a *account) publish(g grant, unkept bool) {
	if err := a.service.changeProfile(a.name, func(p *profile) {
		switch {
		case unkept && p.SignIn == g.SignIn:
			p.SignIn = ""
		case !unkept && p.SignIn == "":
			p.SignIn = g.SignIn
		}
	}); err != nil {
		a.service.host.Log.Warn("where a ChatGPT sign-in is known could not be kept", "connection", a.name, "error", err)
	}
}

func busy() error {
	return &api.Error{Kind: api.Overloaded, Message: "the ChatGPT sign-in could not be renewed in time"}
}

// refresh gets the next tokens for g.
func (s *Service) refresh(ctx context.Context, g *grant) error {
	got, err := s.tokens(ctx, g.Client, map[string]string{"grant_type": "refresh_token", "refresh_token": g.Refresh})
	switch {
	case err != nil:
		return err
	case len(got.scopes) > 0 && !slices.Contains(got.scopes, planScope):
		return ErrNoPlan
	}
	g.Access, g.Due = got.Access, got.due
	if got.Refresh != "" {
		g.Refresh = got.Refresh
	}
	return nil
}

// keep puts what a sign-in gave in place of whatever there is. The tokens go first:
// who reads the book must find them.
func (a *account) keep(ctx context.Context, g grant, p profile) error {
	raw, err := encode(g)
	if err != nil {
		return err
	}
	unlock, err := keys.Lock(ctx, a.service.host.Folder, a.keyName())
	if err != nil {
		return err
	}
	defer unlock()
	b, err := a.service.read() // another program may have been faster
	if err != nil {
		return err
	}
	if err := sameUser(b.Accounts[a.name], p.Subject); err != nil {
		return err
	}
	unkept := a.service.host.Keys.Keep(ctx, a.keyName(), raw)
	if unkept != nil {
		p.SignIn = "" // other programs would look for it in vain
	}
	if err := a.service.changeProfile(a.name, func(now *profile) { *now = p }); err != nil && unkept == nil {
		unkept = fmt.Errorf("%w: %w", keys.ErrNotKept, err)
	}
	a.take(g, unkept != nil)
	return unkept
}

// SignOut ends the sign-in at OpenAI and here. If the key store can't be read nothing
// changes, since without the tokens nobody could take them back. That nobody was
// signed in is no error. The account keeps its client for the next time.
func (s *Service) SignOut(ctx context.Context, connection string) error {
	a := s.account(connection)
	if _, err := s.read(); err != nil { // for keyName
		return err
	}
	unlock, err := keys.Lock(ctx, s.host.Folder, a.keyName()) // or a renewal could bring it back
	if err != nil {
		return err
	}
	defer unlock()
	b, err := s.read()
	if err != nil {
		return err
	}
	if b.Accounts[connection].SignIn == "" && !a.isUnkept() {
		return nil
	}
	g := a.now()
	if kept, err := s.host.Keys.Fresh(ctx, a.keyName()); err == nil {
		g = readGrant(kept)
	} else if !errors.Is(err, keys.ErrNotFound) && !a.isUnkept() {
		return fmt.Errorf("nothing has changed, since the tokens to take back can't be read: %w", err)
	}
	var revoked error
	if g.Refresh != "" {
		revoked = s.revoke(ctx, g)
	}
	// It goes on without ctx: half of it would be worse than none.
	ctx = context.WithoutCancel(ctx)
	a.take(grant{}, false)
	if err := errors.Join(
		s.changeProfile(connection, func(p *profile) { p.SignIn = "" }), s.host.Keys.Delete(ctx, a.keyName()),
	); err != nil {
		return fmt.Errorf("the ChatGPT sign-in is not used any more, but the key store may still have it: %w", err)
	}
	if revoked != nil {
		s.host.Log.Warn("a ChatGPT sign-in could not be taken back", "connection", connection, "error", revoked)
		return ErrNotRevoked
	}
	return nil
}
