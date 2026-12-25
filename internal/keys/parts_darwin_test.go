package keys

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

// long is a key of so many different bytes.
func long(n int) string {
	var b strings.Builder
	for i := 0; b.Len() < n; i++ {
		b.WriteString(string(rune('a'+i%26)) + "-" + strings.Repeat("x", i%7))
	}
	return b.String()[:n]
}

func (f fake) accounts() string {
	var all []string
	for _, i := range f.items() {
		all = append(all, strings.TrimPrefix(i.Account, "bakery"))
	}
	return strings.Join(all, ",")
}

// store puts items in the place of those that there are.
func (f fake) store(t *testing.T, items []item) {
	t.Helper()
	data, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	f.put(t, "items", string(data))
}

func TestParts(t *testing.T) {
	f := newFake(t)
	one, err := room("deshi", "bakery")
	if err != nil {
		t.Fatal(err)
	}
	part, err := room("deshi", partOf("bakery", "a", maxParts))
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		size  int
		items string // in the order in which they were written
	}{
		{one, ""},
		{one + 1, " part a1, part a2,"},
		{2*part + 1, " part b1, part b2, part b3,"},
		{2 * part, " part a1, part a2,"},
		{7, ""},
		{maxParts * part, " part a1, part a2, part a3, part a4, part a5, part a6, part a7, part a8, part a9," +
			" part a10, part a11, part a12, part a13, part a14, part a15, part a16,"},
		{one + 1, " part b1, part b2,"},
	} {
		mustSet(t, New(), "bakery", long(step.size))
		wantKey(t, New(), "bakery", long(step.size))
		if got := f.accounts(); got != step.items {
			t.Errorf("%d bytes are in %q, want %q", step.size, got, step.items)
		}
	}
	err = New().Set(t.Context(), "bakery", []byte(long(maxParts*part+1)))
	if err == nil || !strings.Contains(err.Error(), "too long") {
		t.Errorf("got %v", err)
	}
	wantKey(t, New(), "bakery", long(one+1)) // the one before is still good

	if strings.Contains(f.runs(), "x-") || strings.Contains(f.runs(), encoded) {
		t.Error("a key is among the arguments")
	}
	if err := New().Delete(t.Context(), "bakery"); err != nil {
		t.Fatal(err)
	}
	if items := f.items(); len(items) != 0 {
		t.Errorf("left are %v", f.accounts())
	}
}

// What a crash left is used by nobody, and is gone with the next change.
func TestPartsAfterACrash(t *testing.T) {
	f := newFake(t)
	mustSet(t, New(), "bakery", long(8000))
	half := f.items() // the new key's parts before the account's item
	mustSet(t, New(), "bakery", long(9000))
	whole := f.items()
	for name, change := range map[string]func(*Store) error{
		"short":  func(s *Store) error { return s.Set(t.Context(), "bakery", []byte("rye")) },
		"long":   func(s *Store) error { return s.Set(t.Context(), "bakery", []byte(long(6000))) },
		"delete": func(s *Store) error { return s.Delete(t.Context(), "bakery") },
	} {
		f.store(t, append(append([]item{}, whole...), half[:len(half)-1]...))
		wantKey(t, New(), "bakery", long(9000))
		if err := change(New()); err != nil {
			t.Fatal(err)
		}
		if got, want := len(f.items()), map[string]int{"short": 1, "long": 4, "delete": 0}[name]; got != want {
			t.Errorf("after %s there are %d items: %s", name, got, f.accounts())
		}
	}
}

// Parts that don't belong together are no key.
func TestMixedParts(t *testing.T) {
	f := newFake(t)
	mustSet(t, New(), "bakery", long(8000))
	good := f.items()
	last := len(good) - 1
	for name, spoil := range map[string]func([]item) []item{
		"one is missing":    func(i []item) []item { return i[1:] },
		"one is of another": func(i []item) []item { i[0].Value = encode([]byte("other")); return i },
		"one is no part":    func(i []item) []item { i[0].Value = "what"; return i },
		"no hash":           func(i []item) []item { i[last].Value = "parts:a3"; return i },
		"no number":         func(i []item) []item { i[last].Value = "parts:ax:"; return i },
		"nothing":           func(i []item) []item { i[last].Value = "parts:"; return i },
		"below zero":        func(i []item) []item { i[last].Value = "parts:a-3:"; return i },
		"too many":          func(i []item) []item { i[last].Value = "parts:a99999999:"; return i },
	} {
		f.store(t, spoil(append([]item{}, good...)))
		if got, err := New().Get(t.Context(), "bakery"); !errors.Is(err, errMixed) || got != nil {
			t.Errorf("%s: got %.20q, %v", name, got, err)
		}
	}
	mustSet(t, New(), "bakery", long(8000)) // which mends it
	wantKey(t, New(), "bakery", long(8000))
}

// The user's own keychain takes a key in parts. It runs only when asked.
func TestRealParts(t *testing.T) {
	if os.Getenv("DESHI_KEYS_TEST") != "1" {
		t.Skip("DESHI_KEYS_TEST=1 runs it with this computer's own store")
	}
	s := open("deshi test")
	t.Cleanup(func() {
		if err := open("deshi test").Delete(context.Background(), "bakery long"); err != nil {
			t.Error(err)
		}
	})
	for _, size := range []int{9000, 40000, 5000} {
		mustSet(t, s, "bakery long", long(size))
		wantKey(t, open("deshi test"), "bakery long", long(size))
	}
	if err := s.Delete(t.Context(), "bakery long"); err != nil {
		t.Fatal(err)
	}
	for _, half := range []string{"a", "b"} {
		if _, err := findOne(t.Context(), "deshi test", partOf("bakery long", half, 1)); !errors.Is(err, ErrNotFound) {
			t.Errorf("a part is left: %v", err)
		}
	}
}
