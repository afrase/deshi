package fake

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"hash"
	"strings"
)

// prefix follows a conversation to tell whether each thinking block still
// stands where it was made. A real signature holds a fingerprint of what
// came before the block: the system text, the tools and all earlier
// content, compared as parsed JSON and without cache marks. Thinking is
// not part of that, but a block also knows the thinking block before it.
//
// So a signature here is three hashes: of what came before, of the
// thinking block before, and of the block's own text.
type prefix struct {
	before hash.Hash
	role   string
	last   string // the signature of the thinking block before; "" for none
}

const signatureMark = "fake"

func newPrefix(system, tools json.RawMessage) *prefix {
	p := &prefix{before: sha256.New()}
	p.write("system", canonical(system))
	p.write("tools", canonical(tools))
	return p
}

// write adds pieces so that no two lists of pieces look the same.
func (p *prefix) write(pieces ...string) {
	for _, s := range pieces {
		p.before.Write([]byte(digest(s)))
	}
}

// add puts a block other than thinking at the end.
func (p *prefix) add(role string, block json.RawMessage) {
	if role != p.role {
		p.write("role", role)
		p.role = role
	}
	p.write(canonical(block))
}

// sign makes the signature of a thinking block that comes next.
func (p *prefix) sign(text string) string {
	p.last = strings.Join([]string{signatureMark, p.sum(), digest(p.last), digest(text)}, ".")
	return p.last
}

// verify checks a thinking block that comes next. It gives what a real
// server says of a bad one, or "".
func (p *prefix) verify(text, signature string) string {
	parts := strings.Split(signature, ".")
	if len(parts) != 4 || parts[0] != signatureMark {
		return "Invalid `signature` in `thinking` block"
	}
	if parts[3] != digest(text) {
		return "`thinking` blocks cannot be modified. These blocks must remain as they were in the original response."
	}
	// The oldest blocks may be left out, so the first one that is sent
	// needs none before it.
	gap := p.last != "" && parts[2] != digest(p.last)
	if parts[1] != p.sum() || gap {
		return "Invalid `signature` in `thinking` block. The block is bound to a different conversation."
	}
	p.last = signature
	return ""
}

func (p *prefix) sum() string { return hex.EncodeToString(p.before.Sum(nil)) }

func digest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// canonical gives the same text for JSON that means the same, without the
// cache marks of a block or of the blocks in a list.
func canonical(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return string(raw)
	}
	unmark(v)
	if list, ok := v.([]any); ok {
		for _, item := range list {
			unmark(item)
		}
	}
	out, err := json.Marshal(v) // sorts the keys
	if err != nil {
		return string(raw)
	}
	return string(out)
}

func unmark(v any) {
	if block, ok := v.(map[string]any); ok {
		delete(block, "cache_control")
	}
}
