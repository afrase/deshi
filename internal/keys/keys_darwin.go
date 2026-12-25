package keys

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// macOS lets the program that made an item read it without asking the user.
// With its own security tool as that program, neither an update nor another
// program built on this package meets a password prompt.

const (
	storeName  = "keychain"
	lockedText = `the keychain is locked: unlock it in Keychain Access or with "security unlock-keychain", then try again`
	longest    = 10 * time.Second // nothing here waits for a person
)

// Variables, so that a test can put its own program there.
var (
	securityTool = "/usr/bin/security"
	scriptTool   = "/usr/bin/osascript"
)

// encoded comes before the base64 of a stored key. The tool prints what is
// not plain ASCII as hex, and a plain key can look like hex too.
const encoded = "base64:"

func encode(key []byte) string { return encoded + base64.StdEncoding.EncodeToString(key) }

// maxLine is the longest line the tool reads, its newline included. It
// would run the rest of a longer one as another command.
const maxLine = 4095

func systemGet(ctx context.Context, service, account string) ([]byte, error) {
	if err := usable(ctx); err != nil {
		return nil, err
	}
	return find(ctx, service, account)
}

// systemSet reads the key back, because the tool can fail and still exit 0.
func systemSet(ctx context.Context, service, account string, key []byte) error {
	if err := usable(ctx); err != nil {
		return err
	}
	fits, err := room(service, account)
	if err != nil {
		return err
	}
	if len(key) > fits {
		return setParts(ctx, service, account, key)
	}
	if err := setOne(ctx, service, account, encode(key)); err != nil {
		return err
	}
	if err := kept(ctx, service, account, key); err != nil {
		return err
	}
	dropParts(ctx, service, account, "")
	return nil
}

func kept(ctx context.Context, service, account string, key []byte) error {
	found, err := find(ctx, service, account)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	if !bytes.Equal(found, key) {
		return errors.New("the keychain did not keep the key")
	}
	return nil
}

func setOne(ctx context.Context, service, account, value string) error {
	line, err := setLine(service, account, value)
	if err != nil {
		return err
	}
	_, err = security(ctx, line, "-i")
	return err
}

func setLine(service, account, value string) ([]byte, error) {
	return commandLine("add-generic-password", "-U", "-s", service, "-a", account, "-l", service+": "+account, "-w", value)
}

// systemRemove works on a locked keychain too.
func systemRemove(ctx context.Context, service, account string) error {
	err := removeOne(ctx, service, account)
	if err == nil || errors.Is(err, ErrNotFound) {
		dropParts(ctx, service, account, "")
	}
	return err
}

func removeOne(ctx context.Context, service, account string) error {
	_, err := security(ctx, nil, "delete-generic-password", "-s", service, "-a", account)
	return err
}

// status prints what macOS says of the default keychain: 0 or the number of
// an error, and the state, whose lowest bit means unlocked.
const status = `ObjC.import("Security"); const state = Ref(); $.SecKeychainGetStatus(null, state) + " " + state[0]`

// usable looks first whether the keychain is there and unlocked. The
// security tool can't be asked that: it would open a window for the
// password, or offer to make a new keychain.
func usable(ctx context.Context) error {
	out, err := exec.CommandContext(ctx, scriptTool, "-l", "JavaScript", "-e", status).Output()
	var failed, state int
	if err == nil {
		_, err = fmt.Sscan(string(out), &failed, &state)
	}
	switch {
	case err != nil:
		return nil //nolint:nilerr // it can't be told, so the security tool has to say
	case failed != 0:
		return fmt.Errorf("macOS can't use your default keychain (error %d): look at it in Keychain Access", failed)
	case state&1 == 0:
		return ErrLocked
	}
	return nil
}

// security runs macOS's tool. What it says on stderr is dropped, because it
// can quote its input.
func security(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, securityTool, args...) //nolint:gosec // macOS's own tool, and no key among the arguments
	cmd.Stdin = bytes.NewReader(stdin)
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	exit, ended := errors.AsType[*exec.ExitError](err)
	switch {
	case err == nil:
		return out, nil
	case !ended:
		return nil, fmt.Errorf("macOS's security tool could not be run: %w", err)
	}
	// The code is the low byte of the system's error number.
	switch code := exit.ExitCode(); code {
	case 44: // -25300, no such item
		return nil, ErrNotFound
	case 36, 51, 128: // it may not ask, the password was wrong, or nobody gave one
		return nil, ErrLocked
	default:
		return nil, fmt.Errorf("macOS's security tool failed (exit %d)", code)
	}
}

// commandLine writes a command as "security -i" reads it.
func commandLine(args ...string) ([]byte, error) {
	escape := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	quoted := make([]string, len(args))
	for i, arg := range args {
		if !utf8.ValidString(arg) || strings.ContainsFunc(arg, unicode.IsControl) {
			return nil, errors.New("the keychain can't keep a name with a line break or a control character in it")
		}
		quoted[i] = `"` + escape.Replace(arg) + `"`
	}
	line := strings.Join(quoted, " ") + "\n"
	if len(line) > maxLine {
		return nil, fmt.Errorf("the key is too long for the keychain: it needs %d bytes, and macOS's tool takes %d", len(line), maxLine)
	}
	return []byte(line), nil
}
