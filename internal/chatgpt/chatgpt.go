// Package chatgpt lets a connection use the ChatGPT plan of the user, through
// OpenAI's "Sign in with ChatGPT" for open-source programs. All that is only
// OpenAI's is in here. The rest of deshi sees an HTTP client that speaks the
// Responses API as every other server does: it adds the token and puts the
// requests, the list of models and the errors into the form that each side knows.
//
// What it follows is at https://developers.openai.com/siwc/token-sharing-open-source.
package chatgpt

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/afrase/deshi/internal/files"
	"github.com/afrase/deshi/internal/keys"
)

const (
	// Kind is the connect.Connection.Account of a connection that is used this way.
	Kind = "chatgpt"
	// Address is where its requests go. The token goes nowhere else.
	Address = "https://api.openai.com/v1"
	// Usage is where the user sees and limits what programs take of the plan.
	Usage = "https://chatgpt.com/settings/usage"
)

var (
	// ErrDeclined means that the user said no in the browser.
	ErrDeclined = errors.New("the sign-in was declined in the browser")
	// ErrNoPlan means that the user signed in and didn't allow the use of the plan.
	ErrNoPlan = errors.New("you signed in, but did not allow deshi to use your ChatGPT plan: sign in again and allow it")
	// ErrNotRevoked means that the user is signed out here, and OpenAI may not know.
	ErrNotRevoked = errors.New("you are signed out here, but OpenAI did not confirm it: disconnect Deshi in the settings of ChatGPT to be sure")
)

// Host is what the sign-ins need of the program.
type Host struct {
	Keys   *keys.Store
	Folder string // for the locks, and for what is known of the accounts and is no secret
	HTTP   *http.Client
	Log    *slog.Logger
	// Run runs something in a goroutine of its own, and a panic there harms nobody.
	// It says no when the program is about to end.
	Run func(func()) bool
}

// Service has the accounts of all connections. It may be used by many at a time.
type Service struct {
	host Host

	mu       sync.Mutex
	accounts map[string]*account // by connection
	// installation is book.Host, once it was read.
	installation string
}

// New asks for nothing yet.
func New(host Host) *Service { return &Service{host: host, accounts: map[string]*account{}} }

func (s *Service) account(connection string) *account {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.accounts[connection]
	if a == nil {
		a = &account{service: s, name: connection, turn: make(chan struct{}, 1)}
		s.accounts[connection] = a
	}
	return a
}

// Secrets are the tokens that a server may have seen from a connection lately. None may
// be in what is said of its answers.
func (s *Service) Secrets(connection string) []string {
	a := s.account(connection)
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.shown)
}

// Status says who is signed in, without a question to anybody. Only OpenAI knows
// if it still holds.
type Status struct {
	SignedIn bool
	Email    string // of the account, also after a sign-out; "" if it isn't known
	// NoPlan says that the user signed in last without allowing the use of the plan.
	NoPlan bool
}

// Status gives that of a connection.
func (s *Service) Status(connection string) (Status, error) {
	b, err := s.read()
	if err != nil {
		return Status{}, err
	}
	p := b.Accounts[connection]
	return Status{SignedIn: p.SignIn != "" || s.account(connection).isUnkept(), Email: p.Email, NoPlan: p.NoPlan}, nil
}

// The file with what is no secret. That the user is signed in stands there too, so
// that nobody asks the key store in vain: some want a password for each question.
const (
	bookName = "chatgpt.json"
	lockName = "chatgpt.lock"
)

type book struct {
	// Host is this installation, as OpenAI wants to tell them apart. It says nothing of
	// the user, and no other is ever made.
	Host     string             `json:"host_id"`
	Accounts map[string]profile `json:"accounts"` // by connection
}

type profile struct {
	Client  string `json:"client_id"` // which OpenAI gave this account, for good
	Subject string `json:"subject,omitempty"`
	Email   string `json:"email,omitempty"`
	// SignIn is another text after each sign-in, and "" if nobody is signed in. By it a
	// program knows that another one has changed the tokens.
	SignIn string `json:"sign_in,omitempty"`
	NoPlan bool   `json:"no_plan,omitempty"`
}

func (s *Service) read() (book, error) {
	var b book
	if err := files.ReadJSON(filepath.Join(s.host.Folder, bookName), &b); err != nil {
		return book{}, err
	}
	if b.Host != "" {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.installation = b.Host
	}
	return b, nil
}

// change changes the book, while no other program does.
func (s *Service) change(do func(*book)) error {
	return files.Locked(filepath.Join(s.host.Folder, lockName), func() error {
		b, err := s.read()
		if err != nil {
			return err
		}
		if b.Host == "" {
			b.Host = hostID()
		}
		if b.Accounts == nil {
			b.Accounts = map[string]profile{}
		}
		do(&b)
		raw, err := encode(b)
		if err != nil {
			return err
		}
		return files.WriteJSON(filepath.Join(s.host.Folder, bookName), raw)
	})
}

// changeProfile changes what is known of one account.
func (s *Service) changeProfile(connection string, do func(*profile)) error {
	return s.change(func(b *book) {
		p := b.Accounts[connection]
		do(&p)
		b.Accounts[connection] = p
	})
}

// known gives the installation and what is known of an account. Both are on the disk
// before anybody hears of them.
func (s *Service) known(connection string) (host string, p profile, err error) {
	b, err := s.read()
	if err == nil && b.Host == "" {
		if err = s.change(func(*book) {}); err == nil {
			b, err = s.read()
		}
	}
	return b.Host, b.Accounts[connection], err
}

// hostID is a random UUID of version 4, in the form that OpenAI takes.
func hostID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // it never fails
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("urn:uuid:%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// Begin says that a sign-in for a connection begins, and gives what ends it. There is
// one at a time: the end of one could undo what the other has done.
func (s *Service) Begin(connection string) (end func(), err error) {
	a := s.account(connection)
	if !a.signing.CompareAndSwap(false, true) {
		return nil, fmt.Errorf("a ChatGPT sign-in for the connection %q is waiting in the browser already", connection)
	}
	return func() { a.signing.Store(false) }, nil
}

// Knows says whether anything is known of an account, also if its connection is gone.
func (s *Service) Knows(connection string) (bool, error) {
	b, err := s.read()
	_, ok := b.Accounts[connection]
	return ok, err
}

// Forget signs out and drops all that is known of an account, for a connection that is
// deleted or gone. That OpenAI didn't hear of it is only logged.
func (s *Service) Forget(ctx context.Context, connection string) error {
	if known, err := s.Knows(connection); err != nil || !known {
		return err
	}
	if err := s.SignOut(ctx, connection); errors.Is(err, ErrNotRevoked) {
		s.host.Log.Warn("a ChatGPT sign-in is gone here, but OpenAI did not confirm it", "connection", connection)
	} else if err != nil {
		return err
	}
	return s.change(func(b *book) { delete(b.Accounts, connection) })
}

// cleanError gives an error as it is, unless a secret is in its words. Go's own never
// have one, but the program may bring a client of its own.
func cleanError(err error, secrets ...string) error {
	if words := err.Error(); clean(words, secrets...) != words {
		return errors.New(clean(words, secrets...))
	}
	return err
}

// clean takes secrets out of a text that came from outside.
func clean(text string, secrets ...string) string {
	for _, secret := range secrets {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "[key]")
		}
	}
	return text
}
