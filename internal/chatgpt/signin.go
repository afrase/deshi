package chatgpt

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"

	"github.com/afrase/deshi/internal/keys"
)

const (
	// newClient asks OpenAI to register this program for the user. It is no client itself.
	newClient = "dynamic_agent_client"
	// appName is what the user reads there.
	appName = "Deshi"
)

var clientForm = regexp.MustCompile(`^[A-Za-z0-9_-]{1,200}$`)

// SignIn has the user sign in with the browser, for one connection. open has to show
// an address of OpenAI's there; it begins with https:// and has no secret in it. The
// browser comes back to a port of this machine, so it has to run here.
//
// The error is keys.ErrNotKept if all went well and only the key store could not take
// it: the user is signed in until this program ends.
func (s *Service) SignIn(ctx context.Context, connection string, open func(address string) error) error {
	host, before, err := s.known(connection)
	if err != nil {
		return err
	}
	d, err := newDoor(ctx)
	if err != nil {
		return err
	}
	defer d.close() //nolint:contextcheck // it closes also if ctx is over
	nonce, verifier := rand.Text(), rand.Text()+rand.Text()
	came, err := d.wait(ctx, addressFor(host, before, d, nonce, verifier), open)
	if err != nil {
		return err
	}
	client, err := clientIn(came, before.Client)
	if err != nil {
		return err
	}
	// Half of what follows would leave a registration or tokens that nobody knows. So a
	// user who gives up now is only heard at the end.
	asked := ctx
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), renewLimit)
	defer cancel()
	if before.Client == "" {
		if err := s.changeProfile(connection, func(p *profile) {
			if p.Client == "" { // else another program was faster, and it is that one's
				p.Client = client
			}
		}); err != nil {
			return err
		}
	}
	got, err := s.tokens(ctx, client, map[string]string{
		"grant_type": "authorization_code", "code": came.code, "code_verifier": verifier, "redirect_uri": d.address(),
	})
	if err != nil {
		s.dropUnknown(connection, err)
		return fmt.Errorf("the sign-in worked in the browser, but gave no token: %w", err)
	}
	who, err := s.identify(ctx, got.ID, client, nonce)
	g := grant{SignIn: rand.Text(), Client: client, Access: got.Access, Refresh: got.Refresh, Due: got.due}
	switch {
	case err != nil:
		err = fmt.Errorf("who signed in could not be checked: %w", err)
	case sameUser(before, who.Subject) != nil:
		err = sameUser(before, who.Subject)
	case asked.Err() != nil:
		err = context.Cause(asked)
	case !slices.Contains(got.scopes, planScope):
		p := profile{Client: client, Subject: who.Subject, Email: who.Email, NoPlan: true}
		err = errors.Join(ErrNoPlan, s.changeProfile(connection, func(now *profile) {
			if sameUser(*now, p.Subject) == nil {
				p.SignIn = now.SignIn
				*now = p
			}
		}))
	case got.Refresh == "":
		err = errors.New("OpenAI gave no token to stay signed in with")
	default:
		err = s.account(connection).keep(ctx, g, profile{Client: client, Subject: who.Subject, Email: who.Email, SignIn: g.SignIn})
		if err == nil || errors.Is(err, keys.ErrNotKept) {
			return err
		}
	}
	if g.Refresh != "" { // nobody will use it
		if failed := s.revoke(ctx, g); failed != nil {
			s.host.Log.Warn("a ChatGPT sign-in that is not used could not be taken back", "connection", connection, "error", failed)
		}
	}
	return err
}

// sameUser says no to another user than the one that a connection had before.
func sameUser(p profile, subject string) error {
	if p.Subject == "" || p.Subject == subject {
		return nil
	}
	name := ""
	if p.Email != "" {
		name = " (" + p.Email + ")"
	}
	return fmt.Errorf("that is another ChatGPT account than before%s: use that one, or make a second connection for the other", name)
}

// clientIn reads what the browser brought, and gives the client that it is for. before
// is the one of this account, "" for a new registration.
func clientIn(came arrival, before string) (string, error) {
	client := came.client
	if client == "" {
		client = before
	}
	switch {
	case came.issuer != "" && came.issuer != issuer:
		return "", errors.New("the answer in the browser is not from OpenAI")
	case came.problem == "access_denied":
		return "", ErrDeclined
	case came.problem != "":
		return "", fmt.Errorf("OpenAI refused the sign-in: %s", line(came.problem+" "+came.words))
	case came.code == "", !clientForm.MatchString(client), client == newClient:
		return "", errors.New("OpenAI did not finish the sign-in: try it again")
	case before != "" && client != before:
		return "", errors.New("OpenAI answered for another registration than this connection's: try it again")
	}
	return client, nil
}

// dropUnknown has the next sign-in register anew, if OpenAI doesn't know the client.
func (s *Service) dropUnknown(connection string, err error) {
	if !isUnknownClient(err) {
		return
	}
	if err := s.changeProfile(connection, func(p *profile) { p.Client = "" }); err != nil {
		s.host.Log.Warn("a ChatGPT registration could not be dropped", "connection", connection, "error", err)
	}
}

// addressFor is where the browser goes. An ID token could go there to skip the choice
// of the account, but programs that open a browser get the address as an argument,
// which others on this machine can read.
func addressFor(host string, p profile, d *door, nonce, verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{
		"response_type": {"code"}, "redirect_uri": {d.address()}, "scope": {scopes}, "resource": {Address},
		"state": {d.state}, "nonce": {nonce}, "ext_agent_host_id": {host},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
	}
	if p.Client == "" {
		q.Set("client_id", newClient)
		q.Set("agent_name_hint", appName)
	} else {
		q.Set("client_id", p.Client)
	}
	if p.Client != "" && p.Email != "" {
		q.Set("login_hint", p.Email)
	}
	if p.NoPlan { // else nobody would be asked again
		q.Set("prompt", "consent")
	}
	return authorizeURL + "?" + q.Encode()
}
