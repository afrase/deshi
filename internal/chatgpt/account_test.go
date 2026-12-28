package chatgpt

import (
	"errors"
	"log/slog"
	"testing"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/chatgpt/chatgpttest"
	"github.com/afrase/deshi/internal/keys"
)

// A program can wait for its turn to renew while the one before it finds that the key
// store takes no new tokens. What is there then is spent.
func TestRenewalAfterOneThatWasNotKept(t *testing.T) {
	o, memory, folder := chatgpttest.New(t), &keys.Memory{}, t.TempDir()
	program := func() *account {
		run := func(do func()) bool { go do(); return true }
		return New(Host{
			Keys: memory.Store(), Folder: folder, HTTP: chatgpttest.Client(o.URL), Log: slog.New(slog.DiscardHandler), Run: run,
		}).account("plan")
	}
	first, waits := program(), program()
	if err := first.service.SignIn(t.Context(), "plan", o.Browser); err != nil {
		t.Fatal(err)
	}
	used, err := waits.token(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	first.publish(first.now(), true)
	err = waits.renewNow(used)
	if e, ok := errors.AsType[*api.Error](err); !ok || e.Kind != api.NoKey || o.Count("renew") != 0 {
		t.Errorf("got %v after %d renewals", err, o.Count("renew"))
	}
}
