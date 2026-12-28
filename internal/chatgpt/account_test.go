package chatgpt

import (
	"errors"
	"log/slog"
	"testing"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/chatgpt/chatgpttest"
	"github.com/afrase/deshi/internal/keys"
)

// programs gives some with the same folder and key store.
func programs(t *testing.T, n int) (all []*account, o *chatgpttest.OpenAI) {
	t.Helper()
	o = chatgpttest.New(t)
	memory, folder := &keys.Memory{}, t.TempDir()
	run := func(do func()) bool { go do(); return true }
	for range n {
		all = append(all, New(Host{
			Keys: memory.Store(), Folder: folder, HTTP: chatgpttest.Client(o.URL), Log: slog.New(slog.DiscardHandler), Run: run,
		}).account("plan"))
	}
	if err := all[0].service.SignIn(t.Context(), "plan", o.Browser); err != nil {
		t.Fatal(err)
	}
	return all, o
}

// A program can wait for its turn to renew while the one before it finds that the key
// store takes no new tokens. What is there then is spent.
func TestRenewalAfterOneThatWasNotKept(t *testing.T) {
	all, o := programs(t, 2)
	first, waits := all[0], all[1]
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

// A chat can read the book just as it comes to say that nobody is signed in, while this
// program has tokens that the store didn't take.
func TestTokensThatWereNotKeptStay(t *testing.T) {
	all, _ := programs(t, 1)
	a := all[0]
	g := a.now()
	a.take(g, true)
	if got, ours := a.drop(); !ours || got != g || a.now() != g {
		t.Error("they are gone")
	}
	a.take(g, false)
	if _, ours := a.drop(); ours || a.now().Access != "" {
		t.Error("they stayed after a sign-out elsewhere")
	}
}
