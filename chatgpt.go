package deshi

import (
	"context"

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
	return h.core.SignInChatGPT(ctx, connection, open)
}

// SignOutChatGPT ends the sign-in of a connection, at OpenAI too. The connection stays,
// and its chats say that somebody has to sign in. That nobody was signed in is no error.
func (h *Harness) SignOutChatGPT(ctx context.Context, connection string) error {
	return h.core.SignOutChatGPT(ctx, connection)
}

// ChatGPT says who is signed in for a connection. It asks no server.
func (h *Harness) ChatGPT(connection string) (ChatGPTStatus, error) {
	return h.core.ChatGPT(connection)
}
