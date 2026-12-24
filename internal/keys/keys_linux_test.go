package keys

import (
	"bufio"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/godbus/dbus/v5"
)

const login = dbus.ObjectPath("/org/freedesktop/secrets/collection/login")

// fake is a Secret Service on a bus of the test's own.
type fake struct {
	bus *dbus.Conn

	mu       sync.Mutex
	next     int
	def      dbus.ObjectPath // the default collection
	locked   bool
	refuse   bool // the user says no
	silent   bool // nobody answers a prompt
	careful  bool // it asks before each change, as KeePassXC does
	prompts  int
	gets     int
	sessions map[dbus.ObjectPath]bool
	items    map[dbus.ObjectPath]*fakeItem
}

type fakeItem struct {
	f          *fake
	path       dbus.ObjectPath
	label      string
	attributes map[string]string
	value      []byte
}

type fakeCollection struct{ f *fake }

// fakePrompt does its work once the user has said yes.
type fakePrompt struct {
	f    *fake
	path dbus.ObjectPath
	work func()
}

func newFake(t *testing.T) *fake {
	t.Helper()
	address := newBus(t)
	bus, err := dbus.Connect(address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	f := &fake{bus: bus, def: login, sessions: map[dbus.ObjectPath]bool{}, items: map[dbus.ObjectPath]*fakeItem{}}
	if err := errors.Join(bus.Export(f, secretsPath, serviceIface), bus.Export(fakeCollection{f}, login, collectionIface)); err != nil {
		t.Fatal(err)
	}
	if _, err := bus.RequestName(secretsName, dbus.NameFlagDoNotQueue); err != nil {
		t.Fatal(err)
	}
	return f
}

// newBus starts a bus with nothing on it, which also starts nothing on
// demand, in place of the user's.
func newBus(t *testing.T) string {
	t.Helper()
	daemon, err := exec.LookPath("dbus-daemon")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("dbus-daemon is missing")
		}
		t.Skip("dbus-daemon is missing")
	}
	folder := t.TempDir()
	config := filepath.Join(folder, "bus.conf")
	if err := os.WriteFile(config, []byte(`<busconfig>
  <type>session</type>
  <listen>unix:path=`+filepath.Join(folder, "bus")+`</listen>
  <auth>EXTERNAL</auth>
  <policy context="default">
    <allow send_destination="*" eavesdrop="true"/>
    <allow eavesdrop="true"/>
    <allow own="*"/>
  </policy>
</busconfig>
`), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(daemon, "--config-file="+config, "--nofork", "--print-address=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	address, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	address = strings.TrimSpace(address)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", address)
	return address
}

func (f *fake) with(do func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	do()
}

func (f *fake) lock(t *testing.T) { t.Helper(); f.with(func() { f.locked, f.refuse = true, true }) }
func (f *fake) hang(t *testing.T) { t.Helper(); f.with(func() { f.locked, f.silent = true, true }) }

func (f *fake) reads(t *testing.T) (n int) {
	t.Helper()
	f.with(func() { n = f.gets })
	return n
}

func (f *fake) newPath(kind string) dbus.ObjectPath {
	f.next++
	return dbus.ObjectPath(fmt.Sprintf("/org/freedesktop/secrets/%s/%d", kind, f.next))
}

func (f *fake) prompt(work func()) dbus.ObjectPath {
	p := &fakePrompt{f: f, path: f.newPath("prompt"), work: work}
	if err := f.bus.Export(p, p.path, promptIface); err != nil {
		panic(err)
	}
	return p.path
}

func (p *fakePrompt) Prompt(string) *dbus.Error {
	f := p.f
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prompts++
	if f.silent {
		return nil
	}
	if !f.refuse {
		p.work()
	}
	if err := f.bus.Emit(p.path, promptIface+".Completed", f.refuse, dbus.MakeVariant("")); err != nil {
		panic(err)
	}
	return nil
}

func (f *fake) ReadAlias(string) (dbus.ObjectPath, *dbus.Error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.def, nil
}

func (f *fake) Unlock(objects []dbus.ObjectPath) ([]dbus.ObjectPath, dbus.ObjectPath, *dbus.Error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.locked {
		return objects, noObject, nil
	}
	return []dbus.ObjectPath{}, f.prompt(func() { f.locked = false }), nil
}

func (f *fake) OpenSession(algorithm string, _ dbus.Variant) (dbus.Variant, dbus.ObjectPath, *dbus.Error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if algorithm != "plain" {
		return dbus.Variant{}, "", dbus.NewError("org.freedesktop.DBus.Error.NotSupported", nil)
	}
	path := f.newPath("session")
	f.sessions[path] = true
	return dbus.MakeVariant(""), path, nil
}

// refused is the error of a locked collection or an unknown session.
func (f *fake) refused(session dbus.ObjectPath) *dbus.Error {
	if f.locked {
		return dbus.NewError("org.freedesktop.Secret.Error.IsLocked", nil)
	}
	if !f.sessions[session] {
		return dbus.NewError("org.freedesktop.Secret.Error.NoSession", nil)
	}
	return nil
}

func (c fakeCollection) SearchItems(attributes map[string]string) ([]dbus.ObjectPath, *dbus.Error) {
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	found := []dbus.ObjectPath{}
	for path, item := range c.f.items {
		if maps.Equal(item.attributes, attributes) {
			found = append(found, path)
		}
	}
	return found, nil
}

func (c fakeCollection) CreateItem(properties map[string]dbus.Variant, s secret, replace bool) (item, prompt dbus.ObjectPath, _ *dbus.Error) {
	f := c.f
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.refused(s.Session); err != nil {
		return "", "", err
	}
	it := &fakeItem{f: f, path: f.newPath("collection/login"), value: s.Value}
	if err := errors.Join(properties[itemIface+".Label"].Store(&it.label), properties[itemIface+".Attributes"].Store(&it.attributes)); err != nil {
		return "", "", dbus.MakeFailedError(err)
	}
	add := func() {
		maps.DeleteFunc(f.items, func(_ dbus.ObjectPath, old *fakeItem) bool {
			return replace && maps.Equal(old.attributes, it.attributes)
		})
		f.items[it.path] = it
		if err := f.bus.Export(it, it.path, itemIface); err != nil {
			panic(err)
		}
	}
	if f.careful {
		return noObject, f.prompt(add), nil
	}
	add()
	return it.path, noObject, nil
}

func (it *fakeItem) GetSecret(session dbus.ObjectPath) (secret, *dbus.Error) {
	it.f.mu.Lock()
	defer it.f.mu.Unlock()
	if err := it.f.refused(session); err != nil {
		return secret{}, err
	}
	it.f.gets++
	return secret{Session: session, Parameters: []byte{}, Value: it.value, ContentType: "text/plain"}, nil
}

func (it *fakeItem) Delete() (dbus.ObjectPath, *dbus.Error) {
	it.f.mu.Lock()
	defer it.f.mu.Unlock()
	remove := func() { delete(it.f.items, it.path) }
	if it.f.careful {
		return it.f.prompt(remove), nil
	}
	remove()
	return noObject, nil
}

// The keyring asks the user itself, and what was asked for then happens.
func TestPrompts(t *testing.T) {
	f := newFake(t)
	f.with(func() { f.careful = true })
	mustSet(t, New(), "bakery", madeUp)
	f.with(func() { f.locked = true })
	wantKey(t, New(), "bakery", madeUp)
	f.with(func() {
		if f.prompts != 2 || len(f.items) != 1 {
			t.Errorf("%d prompts, %d items", f.prompts, len(f.items))
		}
		for _, item := range f.items {
			if item.label != "deshi: bakery" {
				t.Errorf("the label is %q", item.label)
			}
		}
		f.refuse = true
	})
	if err := New().Set(t.Context(), "bakery", []byte("new")); !errors.Is(err, errDismissed) {
		t.Errorf("saving, and the user says no: %v", err)
	}
	if err := New().Delete(t.Context(), "bakery"); !errors.Is(err, errDismissed) {
		t.Errorf("deleting, and the user says no: %v", err)
	}
	wantKey(t, New(), "bakery", madeUp)
	f.with(func() { f.refuse = false })
	if err := New().Delete(t.Context(), "bakery"); err != nil {
		t.Error(err)
	}
	wantNone(t, New(), "bakery")
}

func TestNoKeyring(t *testing.T) {
	f := newFake(t)
	f.with(func() { f.def = noObject })
	if err := New().Set(t.Context(), "bakery", []byte(madeUp)); err == nil || !strings.Contains(err.Error(), "no default collection") {
		t.Errorf("no default collection: %v", err)
	}

	newBus(t)
	if _, err := New().Get(t.Context(), "bakery"); !errors.Is(err, errNoKeyring) {
		t.Errorf("a bus without a keyring: %v", err)
	}

	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	if _, err := New().Get(t.Context(), "bakery"); !errors.Is(err, errNoKeyring) {
		t.Errorf("no bus: %v", err)
	}
}
