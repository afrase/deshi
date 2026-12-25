package keys

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// A key that is too long for one line of the security tool is kept in parts,
// each an item of its own. The item of the account then says which they are.
//
// There are two sets of parts, a and b. A new key goes into the one that isn't
// in use, and only then the account's item is changed. So a reader or a crash
// meets the old key or the new one. It also has a hash of the whole key: a
// reader that is overtaken by two writers would else put together what doesn't
// belong together.

const (
	inParts  = "parts:" // and then as a3:HASH
	maxParts = 16       // which is far more than any token needs
)

var errMixed = errors.New("the keychain has only a part of the key: set the key again")

func partOf(account, half string, i int) string {
	return fmt.Sprintf("%s part %s%d", account, half, i)
}

// room is how many bytes of a key fit into one item.
func room(service, account string) (int, error) {
	line, err := setLine(service, account, encoded)
	if err != nil {
		return 0, err
	}
	return max(0, base64.StdEncoding.DecodedLen((maxLine-len(line))/4*4)), nil
}

// setParts is systemSet for a long key.
func setParts(ctx context.Context, service, account string, key []byte) error {
	size, err := room(service, partOf(account, "a", maxParts))
	if err != nil {
		return err
	}
	if len(key) > size*maxParts {
		return fmt.Errorf("the key is too long for the keychain: it has %d bytes, and %d fit", len(key), size*maxParts)
	}
	half := "a"
	text, err := findOne(ctx, service, account)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	if strings.HasPrefix(text, inParts+half) {
		half = "b"
	}
	n := 0
	for part := range slices.Chunk(key, size) {
		n++
		if err := setOne(ctx, service, partOf(account, half, n), encode(part)); err != nil {
			dropHalf(ctx, service, account, half)
			return err
		}
	}
	sum := sha256.Sum256(key)
	head := inParts + half + strconv.Itoa(n) + ":" + base64.StdEncoding.EncodeToString(sum[:])
	if err := setOne(ctx, service, account, head); err != nil {
		return err
	}
	if err := kept(ctx, service, account, key); err != nil {
		return err
	}
	dropParts(ctx, service, account, half)
	return nil
}

func find(ctx context.Context, service, account string) ([]byte, error) {
	for try := 0; ; try++ {
		text, err := findOne(ctx, service, account)
		if err != nil {
			return nil, err
		}
		head, ok := strings.CutPrefix(text, inParts)
		if !ok {
			return decode(text)
		}
		key, err := join(ctx, service, account, head)
		if !errors.Is(err, errMixed) || try == 2 { // else somebody has just changed it
			return key, err
		}
	}
}

func findOne(ctx context.Context, service, account string) (string, error) {
	out, err := security(ctx, nil, "find-generic-password", "-s", service, "-a", account, "-w")
	return strings.TrimSuffix(string(out), "\n"), err
}

func decode(text string) ([]byte, error) {
	text, ok := strings.CutPrefix(text, encoded)
	key, err := base64.StdEncoding.DecodeString(text)
	if !ok || err != nil {
		return nil, errors.New("the keychain has something else in the key's place: set the key again")
	}
	return key, nil
}

func join(ctx context.Context, service, account, head string) ([]byte, error) {
	which, hash, _ := strings.Cut(head, ":")
	want, err := base64.StdEncoding.DecodeString(hash)
	if err != nil || len(which) < 2 {
		return nil, errMixed
	}
	n, err := strconv.Atoi(which[1:])
	if err != nil || n > maxParts {
		return nil, errMixed
	}
	var key []byte
	for i := range n {
		text, err := findOne(ctx, service, partOf(account, which[:1], i+1))
		if errors.Is(err, ErrNotFound) {
			return nil, errMixed
		}
		if err != nil {
			return nil, err
		}
		part, err := decode(text)
		if err != nil {
			return nil, errMixed
		}
		key = append(key, part...)
	}
	if sum := sha256.Sum256(key); !bytes.Equal(sum[:], want) {
		return nil, errMixed
	}
	return key, nil
}

// dropParts deletes the parts that are in no use any more, all but those of the
// half to keep. If it fails the key is good all the same, and the next change
// tries again.
func dropParts(ctx context.Context, service, account, keep string) {
	for _, half := range []string{"a", "b"} {
		if half != keep {
			dropHalf(ctx, service, account, half)
		}
	}
}

// dropHalf begins with the last one. So whatever ends it, what is left begins
// with the first and is found again.
func dropHalf(ctx context.Context, service, account, half string) {
	n := 0
	for n < maxParts {
		// Without -w it doesn't show what is in it.
		if _, err := security(ctx, nil, "find-generic-password", "-s", service, "-a", partOf(account, half, n+1)); err != nil {
			break
		}
		n++
	}
	for ; n > 0; n-- {
		if removeOne(ctx, service, partOf(account, half, n)) != nil {
			return
		}
	}
}
