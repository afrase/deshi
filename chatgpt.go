package deshi

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/afrase/deshi/internal/chatgpt"
)

// AccountChatGPT is the Connection.Account of one that uses the ChatGPT plan of the
// user. What is special about it is in internal/chatgpt.
const AccountChatGPT = chatgpt.Kind

// ChatGPTUsage is the page where the user sees and limits what programs take of the
// plan. A host should link to it where such a connection is used, and beside an Error
// of KindNoMoney.
const ChatGPTUsage = chatgpt.Usage

// ChatGPTStatus says who is signed in.
type ChatGPTStatus = chatgpt.Status

var (
	// ErrChatGPTDeclined means that the user said no in the browser.
	ErrChatGPTDeclined = chatgpt.ErrDeclined
	// ErrChatGPTNoPlan means that the user signed in and didn't allow the use of the plan.
	ErrChatGPTNoPlan = chatgpt.ErrNoPlan
	// ErrChatGPTNotRevoked means that the user is signed out, but OpenAI didn't confirm it.
	ErrChatGPTNotRevoked = chatgpt.ErrNotRevoked
)

// SignInChatGPT has the user sign in to ChatGPT in the browser, so that chats use the
// plan of that account in place of an API key. If there is no connection of that name
// one is made. Refresh then gets its models. A connection stays with its account: for
// a second one the user needs a second connection.
//
// open has to show the user an address, which begins with https:// and has no key in
// it. An error of open ends the sign-in. The browser comes back to a port of this
// machine, so it has to run here, and the user has five minutes. ctx and Close end it
// sooner. The error is ErrNotKept if the user is signed in only until the program ends.
func (h *Harness) SignInChatGPT(ctx context.Context, connection string, open func(address string) error) error {
	ctx, done, err := h.checking(ctx)
	if err != nil {
		return err
	}
	defer done()
	end, err := h.plans.Begin(connection)
	if err != nil {
		return err
	}
	defer end()
	there, err := h.connections.Has(connection)
	if err != nil {
		return err
	}
	c := Connection{Name: connection, API: APIResponses, BaseURL: chatgpt.Address, Account: AccountChatGPT}
	if there {
		if c, err = h.connections.Get(connection); err != nil {
			return err // it can't be used, and may be one with a key
		}
		if c.Account == "" {
			return fmt.Errorf("the connection %q uses a key: pick another name for the one with ChatGPT", connection)
		}
	}
	// Before the browser too, so that nobody signs in for a name that can't be one.
	if err := errors.Join(h.connections.Check(c), h.checkAccount(c)); err != nil {
		return err
	}
	err = h.plans.SignIn(ctx, connection, func(address string) error {
		err := errFault
		h.protect("", func() { err = open(address) })
		return err
	})
	// Without the plan there is a connection too: only its delete forgets the account.
	if err != nil && !errors.Is(err, ErrNotKept) && !errors.Is(err, ErrChatGPTNoPlan) {
		return err
	}
	if failed := h.withAccount(c); failed != nil {
		return errors.Join(failed, h.plans.Forget(context.WithoutCancel(ctx), connection))
	}
	return err
}

// withAccount makes a connection, unless it is there. Another program may have made or
// deleted one of its name while the user was in the browser.
func (h *Harness) withAccount(c Connection) error {
	there, err := h.connections.Has(c.Name)
	switch {
	case err != nil:
		return err
	case there:
		return h.checkAccount(c)
	}
	return h.SaveConnection(c)
}

// SignOutChatGPT ends the sign-in of a connection, at OpenAI too. The connection stays,
// and its chats say that somebody has to sign in. That nobody was signed in is no error.
func (h *Harness) SignOutChatGPT(ctx context.Context, connection string) error {
	c, err := h.connections.Get(connection)
	if err != nil { // somebody may have edited the file, and the sign-in is still there
		known, failed := h.plans.Knows(connection)
		if failed != nil || !known {
			return errors.Join(err, failed)
		}
		return h.plans.Forget(ctx, connection)
	}
	if c.Account != AccountChatGPT {
		return fmt.Errorf("the connection %q has no ChatGPT sign-in", connection)
	}
	return h.plans.SignOut(ctx, connection)
}

// ChatGPT says who is signed in for a connection. It asks no server.
func (h *Harness) ChatGPT(connection string) (ChatGPTStatus, error) {
	return h.plans.Status(connection)
}

// client gives what makes the requests of a connection.
func (h *Harness) client(c Connection) (*http.Client, error) {
	switch c.Account {
	case "":
		return h.config.HTTP, nil
	case AccountChatGPT:
		return h.plans.Client(c.Name, h.config.HTTP), nil
	default: // the file is of a newer version
		return nil, fmt.Errorf("this version can't sign in to %q", c.Account)
	}
}

// secrets gives what may not be in an error of a connection, beside its key.
func (h *Harness) secrets(c Connection) func() []string {
	if c.Account != AccountChatGPT {
		return nil
	}
	return func() []string { return h.plans.Secrets(c.Name) }
}

// checkAccount says what is wrong with a change of a connection as far as it is about
// an account. A key and an account never take each other's place unnoticed.
func (h *Harness) checkAccount(c Connection) error {
	there, err := h.connections.Has(c.Name)
	if err != nil {
		return err
	}
	var old Connection
	if there {
		old, err = h.connections.Get(c.Name)
	}
	switch {
	case c.Account == "" && err != nil: // this mends the old one, unless that has an account
		known, failed := h.plans.Knows(c.Name)
		if failed == nil && known {
			failed = fmt.Errorf("the connection %q has a ChatGPT sign-in and can't be used as it is: delete it first, or pick another name", c.Name)
		}
		return failed
	case c.Account == "" && old.Account == "":
		return nil
	case err != nil:
		return err
	case there && c.Account != old.Account:
		return fmt.Errorf("the connection %q can't change between a key and a sign-in: delete it first, or pick another name", c.Name)
	case c.Account != AccountChatGPT:
		return fmt.Errorf("this version can't sign in to %q", c.Account)
	case c.Address() != chatgpt.Address || c.KeyEnv != "" || c.API != APIResponses:
		return errors.New("a connection with ChatGPT has a fixed address and API, and no key")
	}
	for _, said := range c.Models {
		if said.API != "" && said.API != APIResponses {
			return errors.New("the models of a connection with ChatGPT have a fixed API")
		}
	}
	return nil
}

func (h *Harness) forgetAccount(name string) error {
	there, err := h.connections.Has(name)
	if err != nil {
		return err
	}
	if c, err := h.connections.Get(name); there && err == nil && c.Account != AccountChatGPT {
		return nil
	}
	return h.plans.Forget(context.Background(), name) // also of one that can't be used or is gone
}
