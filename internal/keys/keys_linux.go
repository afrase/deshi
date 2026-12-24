package keys

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	storeName  = "keyring"
	lockedText = "the keyring is locked: unlock it, then try again"
	longest    = time.Minute // the keyring may ask the user for the password
)

// The names of the freedesktop Secret Service, version 0.2.
const (
	secretsName     = "org.freedesktop.secrets"
	secretsPath     = dbus.ObjectPath("/org/freedesktop/secrets")
	serviceIface    = "org.freedesktop.Secret.Service"
	collectionIface = "org.freedesktop.Secret.Collection"
	itemIface       = "org.freedesktop.Secret.Item"
	promptIface     = "org.freedesktop.Secret.Prompt"
	noObject        = dbus.ObjectPath("/") // no prompt is needed, or no collection is there
)

var (
	errNoKeyring = errors.New("no keyring was found: start gnome-keyring, or KeePassXC with its Secret Service on")
	errDismissed = errors.New("the keyring asked, and the answer was no")
)

// secret is the Secret Service's own struct. In a plain session Value is
// the secret as it is, which only crosses the user's own bus.
type secret struct {
	Session     dbus.ObjectPath
	Parameters  []byte
	Value       []byte
	ContentType string
}

// keyring is one call's connection to the default collection, unlocked.
type keyring struct {
	bus        *dbus.Conn
	collection dbus.ObjectPath
	session    dbus.ObjectPath
}

func systemGet(ctx context.Context, service, account string) ([]byte, error) {
	k, err := connect(ctx)
	if err != nil {
		return nil, err
	}
	defer k.close()
	items, err := k.find(ctx, service, account)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, ErrNotFound
	}
	var s secret
	err = k.call(ctx, items[0], itemIface+".GetSecret", []any{&s}, k.session)
	return s.Value, err
}

func systemSet(ctx context.Context, service, account string, key []byte) error {
	k, err := connect(ctx)
	if err != nil {
		return err
	}
	defer k.close()
	properties := map[string]dbus.Variant{
		itemIface + ".Label":      dbus.MakeVariant(service + ": " + account),
		itemIface + ".Attributes": dbus.MakeVariant(attributes(service, account)),
	}
	value := secret{Session: k.session, Parameters: []byte{}, Value: key, ContentType: "text/plain"}
	var item, prompt dbus.ObjectPath
	const replace = true
	if err := k.call(ctx, k.collection, collectionIface+".CreateItem", []any{&item, &prompt}, properties, value, replace); err != nil {
		return err
	}
	return k.ask(ctx, prompt)
}

func systemRemove(ctx context.Context, service, account string) error {
	k, err := connect(ctx)
	if err != nil {
		return err
	}
	defer k.close()
	items, err := k.find(ctx, service, account)
	if err != nil {
		return err
	}
	for _, item := range items {
		var prompt dbus.ObjectPath
		if err := k.call(ctx, item, itemIface+".Delete", []any{&prompt}); err != nil {
			return err
		}
		if err := k.ask(ctx, prompt); err != nil {
			return err
		}
	}
	return nil
}

func attributes(service, account string) map[string]string {
	return map[string]string{"service": service, "account": account}
}

// connect opens a connection of its own, which ends with ctx, and unlocks
// the default collection. The keyring forgets the session and takes back
// its prompt when the connection closes.
func connect(ctx context.Context) (*keyring, error) {
	address := busAddress()
	if address == "" {
		return nil, errNoKeyring
	}
	bus, err := dbus.Connect(address, dbus.WithContext(ctx))
	if err != nil {
		return nil, fmt.Errorf("%w (%w)", errNoKeyring, err)
	}
	k := &keyring{bus: bus}
	if err := k.open(ctx); err != nil {
		k.close()
		return nil, err
	}
	return k, nil
}

func (k *keyring) close() { _ = k.bus.Close() }

func (k *keyring) open(ctx context.Context) error {
	if err := k.call(ctx, secretsPath, serviceIface+".ReadAlias", []any{&k.collection}, "default"); err != nil {
		return err
	}
	if k.collection == noObject {
		return errors.New("the keyring has no default collection to keep a key in: make one in its own app")
	}
	var unlocked []dbus.ObjectPath
	var prompt dbus.ObjectPath
	if err := k.call(ctx, secretsPath, serviceIface+".Unlock", []any{&unlocked, &prompt}, []dbus.ObjectPath{k.collection}); err != nil {
		return err
	}
	if err := k.ask(ctx, prompt); errors.Is(err, errDismissed) {
		return ErrLocked
	} else if err != nil {
		return err
	}
	var output dbus.Variant
	return k.call(ctx, secretsPath, serviceIface+".OpenSession", []any{&output, &k.session}, "plain", dbus.MakeVariant(""))
}

func (k *keyring) find(ctx context.Context, service, account string) ([]dbus.ObjectPath, error) {
	var items []dbus.ObjectPath
	err := k.call(ctx, k.collection, collectionIface+".SearchItems", []any{&items}, attributes(service, account))
	return items, err
}

// call calls a method and stores its answer in out.
func (k *keyring) call(ctx context.Context, path dbus.ObjectPath, method string, out []any, args ...any) error {
	err := k.bus.Object(secretsName, path).CallWithContext(ctx, method, 0, args...).Store(out...)
	if err == nil {
		return nil
	}
	if e, ok := errors.AsType[dbus.Error](err); ok {
		switch {
		case e.Name == "org.freedesktop.DBus.Error.ServiceUnknown", e.Name == "org.freedesktop.DBus.Error.NameHasNoOwner",
			strings.HasPrefix(e.Name, "org.freedesktop.DBus.Error.Spawn."):
			return errNoKeyring
		case e.Name == "org.freedesktop.Secret.Error.IsLocked":
			return ErrLocked
		}
	}
	return fmt.Errorf("the keyring failed at %s: %w", method[strings.LastIndexByte(method, '.')+1:], err)
}

// ask shows the keyring's own window, if it needs one, and waits for the
// user's answer.
func (k *keyring) ask(ctx context.Context, prompt dbus.ObjectPath) error {
	if prompt == noObject {
		return nil
	}
	answers := make(chan *dbus.Signal, 8)
	k.bus.Signal(answers)
	if err := k.bus.AddMatchSignalContext(ctx, dbus.WithMatchObjectPath(prompt),
		dbus.WithMatchInterface(promptIface), dbus.WithMatchMember("Completed")); err != nil {
		return err
	}
	if err := k.call(ctx, prompt, promptIface+".Prompt", nil, ""); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case answer, ok := <-answers:
			if !ok {
				return dbus.ErrClosed
			}
			if answer.Path != prompt || answer.Name != promptIface+".Completed" || len(answer.Body) == 0 {
				continue
			}
			if dismissed, _ := answer.Body[0].(bool); dismissed {
				return errDismissed
			}
			return nil
		}
	}
}

// busAddress is where the user's session bus is, or "". It never starts a
// bus, as the D-Bus library would.
func busAddress() string {
	if address := os.Getenv("DBUS_SESSION_BUS_ADDRESS"); address != "" && address != "autolaunch:" {
		return address
	}
	folder := os.Getenv("XDG_RUNTIME_DIR")
	if folder == "" {
		folder = fmt.Sprintf("/run/user/%d", os.Getuid())
	}
	socket := filepath.Join(folder, "bus")
	//nolint:gosec // the user's own folder, and nothing is read
	if info, err := os.Stat(socket); err != nil || info.Mode().Type() != os.ModeSocket {
		return ""
	}
	return "unix:path=" + dbus.EscapeBusAddressValue(socket)
}
