package signin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/afrase/deshi/internal/files"
	"github.com/afrase/deshi/internal/keys"
)

// How long a renewal may take: the wait for another program that is at it, the
// key store and the server.
const renewLimit = 90 * time.Second

// farewell is how long a server has to hear of a sign-out.
const farewell = 10 * time.Second

// Host is what an account needs of the program.
type Host struct {
	Keys   *keys.Store
	Folder string // for locks and for the marks of who is signed in
	HTTP   *http.Client
	Log    *slog.Logger
	// Run runs something in a goroutine of its own, and a panic there harms nobody.
	// It says no when the program is about to end.
	Run func(func()) bool
}

// Account is the sign-in to one address. All connections there share it, so what
// one of them gets the others have too. It may be used by many at a time.
type Account struct {
	host Host
	name string        // in the key store
	turn chan struct{} // holds a word while somebody changes what is kept

	mu     sync.Mutex
	server Server
	grant  grant    // as far as this program knows
	unkept bool     // it is not stored, or no mark says that it is
	seen   []string // tokens that no text may show
}

// NewAccount gives the one that the key store has under that name. It asks for
// nothing yet.
func NewAccount(host Host, name string, server Server) *Account {
	return &Account{host: host, name: name, turn: make(chan struct{}, 1), server: server}
}

// Meet says how the server is written down now: another key for a gateway doesn't
// make it another account.
func (a *Account) Meet(server Server) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.server = server
}

func (a *Account) now() grant {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.grant
}

const maxSeen = 40

func (a *Account) take(g grant) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.grant = g
	for _, secret := range []string{g.Access, g.Refresh, g.Client.Secret} {
		if secret != "" && !slices.Contains(a.seen, secret) {
			a.seen = append(a.seen, secret)
		}
	}
	if more := len(a.seen) - maxSeen; more > 0 {
		a.seen = slices.Delete(a.seen, 0, more)
	}
}

// Clean takes the tokens out of a text.
func (a *Account) Clean(text string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, secret := range a.seen {
		text = strings.ReplaceAll(text, secret, "***")
	}
	return text
}

func (a *Account) agent() (*agent, Server, error) {
	a.mu.Lock()
	server := a.server
	a.mu.Unlock()
	agent, err := newAgent(server, a.host.HTTP, a.Clean)
	return agent, server, err
}

// What a mark says.
const (
	markIn     = "signed in\n"
	markClient = "only the client\n" // the user has to sign in again
)

// mark is a file that says what the key store has for the account. Without it
// nobody asks there: some systems would want a password from the user, and for a
// server that needs no sign-in at all.
func (a *Account) mark() string {
	sum := sha256.Sum256([]byte(a.name))
	return filepath.Join(a.host.Folder, "signed-in", hex.EncodeToString(sum[:8]))
}

// marked gives "" if there is nothing.
func (a *Account) marked() string {
	says, err := os.ReadFile(a.mark())
	if err != nil {
		return ""
	}
	return string(says)
}

func (a *Account) setMark(says string) error {
	path := a.mark()
	if a.marked() == says {
		return nil
	}
	if says == "" {
		return os.Remove(path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return files.Replace(path, []byte(says))
}

// SignedIn says whether there is a sign-in, without a question to anybody. Only
// the server knows if it still holds.
func (a *Account) SignedIn() bool {
	a.mu.Lock()
	ours := a.unkept && a.grant.Access != ""
	a.mu.Unlock()
	return ours || a.marked() == markIn
}

// Load gets what the key store has now: another program may have signed in or out
// since. Trouble with the store shows when the server wants a token.
func (a *Account) Load(ctx context.Context) {
	if !a.SignedIn() {
		a.take(grant{})
		return
	}
	kept, err := a.host.Keys.Fresh(ctx, a.name)
	switch {
	case err == nil:
		a.take(read(kept))
	case errors.Is(err, keys.ErrNotFound):
		a.take(grant{})
	}
}

// SignIn has the user sign in and keeps what comes of it. challenge has the
// WWW-Authenticate headers with which the server refused somebody. The address for the
// browser goes to open. The error is keys.ErrNotKept if all went well and only
// the key store could not take it: then it is known until this program ends.
func (a *Account) SignIn(ctx context.Context, challenge []string, open func(address string) error) error {
	agent, server, err := a.agent()
	if err != nil {
		return err
	}
	server.Challenge = challenge
	old := a.now()
	if kept, err := a.host.Keys.Fresh(ctx, a.name); err == nil {
		old = read(kept)
		a.take(old) // so that its tokens are in no error
	}
	got, err := signIn(ctx, agent, server, old, open)
	if err != nil {
		if got.Doubtful && !old.Doubtful {
			a.doubt(ctx, got.Client.ID)
		}
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		return err
	}
	// It can't be had again, so it is kept whatever ctx says by now.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), renewLimit)
	defer cancel()
	return a.keep(ctx, got)
}

// keep puts a grant in place of whatever there is. The server has given it by
// now and may not do so again, so trouble with a file doesn't stop it.
func (a *Account) keep(ctx context.Context, g grant) error {
	raw, err := json.Marshal(g)
	if err != nil {
		return err
	}
	a.take(g)
	unlock, unlocked := keys.Lock(ctx, a.host.Folder, a.name)
	if unlocked == nil {
		defer unlock()
	}
	unmarked := a.setMark(markIn)
	return a.kept(unmarked, a.host.Keys.Keep(ctx, a.name, raw))
}

// kept takes note of whether a grant is stored, and marked as there: without the
// mark no program looks for it, not even this one when it is started again.
func (a *Account) kept(unmarked, unkept error) error {
	a.mu.Lock()
	a.unkept = unmarked != nil || unkept != nil
	a.mu.Unlock()
	switch {
	case unkept != nil:
		_ = a.setMark("") // it would only be asked for in vain
		return unkept
	case unmarked != nil:
		return fmt.Errorf("%w: %w", keys.ErrNotKept, unmarked)
	}
	return nil
}

// doubt has the next sign-in register a new client. The tokens stay as they are.
func (a *Account) doubt(ctx context.Context, id string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), renewLimit)
	defer cancel()
	a.warn(a.change(ctx, func(_ context.Context, now grant) (grant, bool, error) {
		now.Doubtful = true
		return now, now.Client.ID == id, nil
	}))
}

// SignOut forgets the sign-in, in this program and in the key store, and then
// tells the authorization server if it wants to know. Also after an error of the
// server it is forgotten. But if the key store can't be read nothing changes, since
// without the tokens nobody could take them back any more.
func (a *Account) SignOut(ctx context.Context) error {
	g, kept := a.forget(ctx, true)
	if g.RevokeURL == "" {
		return kept
	}
	ctx, cancel := context.WithTimeout(ctx, farewell)
	defer cancel()
	agent, _, err := a.agent()
	if err == nil {
		err = agent.revoke(ctx, g)
	}
	if err != nil {
		err = fmt.Errorf("it is forgotten here, but %s was not told and may take it until it runs out: %w", hostOf(g.RevokeURL), err)
	}
	return errors.Join(kept, err)
}

// Forget is SignOut without a word to any server.
func (a *Account) Forget(ctx context.Context) error {
	if a.marked() == "" && !a.SignedIn() {
		return nil
	}
	_, err := a.forget(ctx, false)
	return err
}

// forget gives what it has forgotten. needed says that it is no use without that.
func (a *Account) forget(ctx context.Context, needed bool) (grant, error) {
	unlock, err := keys.Lock(ctx, a.host.Folder, a.name) // or a refresh could bring it back
	if err != nil {
		return grant{}, err
	}
	defer unlock()
	g := a.now()
	there := a.marked() != ""
	kept, err := a.host.Keys.Fresh(ctx, a.name)
	switch {
	case err == nil:
		g, there = read(kept), true
	case ctx.Err() != nil:
		return grant{}, ctx.Err()
	case needed && !errors.Is(err, keys.ErrNotFound) && a.marked() == markIn:
		return grant{}, fmt.Errorf("nothing has changed, since the tokens to take back can't be read: %w", err)
	}
	a.take(g) // so that its tokens are in no error
	a.take(grant{})
	a.mu.Lock()
	a.unkept = false
	a.mu.Unlock()
	if !there {
		return g, nil
	}
	// It goes on without ctx: half of it would be worse than none.
	if err := errors.Join(a.setMark(""), a.host.Keys.Delete(context.WithoutCancel(ctx), a.name)); err != nil {
		return g, fmt.Errorf("it is not used any more, but the key store may still have it: %w", err)
	}
	return g, nil
}

// change changes what is kept, while no other program does. do says whether there
// is something to change.
func (a *Account) change(ctx context.Context, do func(ctx context.Context, now grant) (grant, bool, error)) error {
	var next grant
	var unmarked error
	stored := false
	err := a.host.Keys.Update(ctx, a.host.Folder, a.name, func(ctx context.Context, kept []byte) ([]byte, error) {
		now := read(kept)
		a.take(now)
		var changed bool
		var err error
		if next, changed, err = do(ctx, now); err != nil || !changed {
			return nil, err
		}
		stored = true
		says := markClient
		if next.Access != "" {
			says = markIn
		}
		unmarked = a.setMark(says) // before it is stored, or after a crash nobody would look for it
		return json.Marshal(next)
	})
	if err == nil || errors.Is(err, keys.ErrNotKept) {
		a.take(next)
	}
	if stored {
		return a.kept(unmarked, err)
	}
	return err
}

// warn is for what only a developer needs. No error here has a token in it.
func (a *Account) warn(err error) {
	if err == nil {
		return
	}
	a.mu.Lock()
	host := hostOf(a.server.URL)
	a.mu.Unlock()
	a.host.Log.Warn("the sign-in to a tool server could not be kept as it is now", "host", host, "error", err)
}

func (a *Account) goesTo(u *url.URL) bool {
	a.mu.Lock()
	address := a.server.URL
	a.mu.Unlock()
	server, err := url.Parse(address)
	return err == nil && sameOrigin(u, server) && (u.Scheme == "https" || isLoopback(u.Hostname()))
}
