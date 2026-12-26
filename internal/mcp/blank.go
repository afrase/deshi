package mcp

import (
	"cmp"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// blank takes secrets out of a text.
type blank struct {
	known *strings.Replacer
	later func(string) string // for those that came later; nil if there are none
}

// Replace gives the text without them.
func (b blank) Replace(text string) string {
	if b.later != nil {
		text = b.later(text)
	}
	return b.known.Replace(text)
}

func newBlank(config Config) blank { return blankOf(config.Hidden(), config.Clean) }

// minOwn is the size from which on a value is taken out of what a server says of
// itself. There a shorter one is most likely a word that it means: one that is set to
// "postgres" speaks of it.
const minOwn = 16

// newOwn makes the blank for what a server says of itself.
func newOwn(config Config) blank {
	return blankOf(slices.DeleteFunc(config.Hidden(), func(secret string) bool { return len(secret) < minOwn }), config.Clean)
}

func blankOf(secrets []string, later func(string) string) blank {
	var pairs []string
	for _, secret := range secrets {
		// In JSON a quote or a backslash in it looks different.
		if typed := string(encode(secret)); len(typed) > 2 && typed[1:len(typed)-1] != secret {
			pairs = append(pairs, typed[1:len(typed)-1], "***")
		}
		pairs = append(pairs, secret, "***")
	}
	return blank{strings.NewReplacer(pairs...), later}
}

// unkeyed takes secrets out of a schema: out of its descriptions, and with each
// default that has one, as that of an argument for the key. The server knows it
// without being told. Names stay as they are, or nobody could call the tool.
func (c *Client) unkeyed(schema any) any {
	switch v := schema.(type) {
	case []any:
		for i := range v {
			v[i] = c.unkeyed(v[i])
		}
	case map[string]any:
		for name, value := range v {
			text, ok := value.(string)
			switch {
			case !ok:
				v[name] = c.unkeyed(value)
			case name == "description" || name == "title":
				v[name] = c.own.Replace(text)
			case name == "default" && c.clean.Replace(text) != text:
				delete(v, name)
			}
		}
	}
	return schema
}

// minSecret is the size from which on a value is taken for a secret. A shorter
// one, as a 1 that turns something on, would make every text unreadable.
const minSecret = 4

// Hidden gives what no text may show, the longer ones first: Secrets, and what
// people type as a key into Headers, URL and Args. Nobody says which part of an
// address or an argument is one, so there it goes by the look and by the name
// before it. A word too many is a small harm.
func (c Config) Hidden() []string {
	var f finder
	for _, secret := range c.Secrets {
		// Of one with several lines, as a private key, each stands for itself.
		f.take(append(strings.Split(secret, "\n"), secret)...)
	}
	for _, value := range c.Headers {
		// The server may repeat a key without the word before it.
		f.take(append(strings.Fields(value), value)...)
	}
	f.address(c.URL)
	f.dir = c.Dir
	f.arguments(c.Args)
	secrets := slices.DeleteFunc(f.found, func(secret string) bool {
		return len(secret) < minSecret || slices.Contains(noSecrets, strings.ToLower(secret))
	})
	// Of two that begin alike the longer one has to go first.
	slices.SortFunc(secrets, func(a, b string) int { return cmp.Or(cmp.Compare(len(b), len(a)), cmp.Compare(a, b)) })
	return slices.Compact(secrets)
}

// noSecrets stand where a key does, and are none.
var noSecrets = []string{"bearer", "basic", "token", "true", "false", "none", "null"}

// finder collects what may be a key.
type finder struct {
	dir   string // where the program runs
	found []string
}

func (f *finder) take(secrets ...string) { f.found = append(f.found, secrets...) }

// address takes the keys in one, as they are and as they stand there.
func (f *finder) address(text string) {
	u, err := url.Parse(text)
	if err != nil || u.Host == "" {
		return
	}
	_, typed, _ := strings.Cut(text, "://")
	typed, _, _ = strings.Cut(typed, "@")
	name, secret, _ := strings.Cut(typed, ":")
	if password, ok := u.User.Password(); ok {
		f.take(password, secret)
	} else if u.User != nil {
		f.take(u.User.Username(), name) // some want their key there
	}
	for _, values := range u.Query() {
		for _, value := range values {
			f.take(value, url.QueryEscape(value))
		}
	}
	for part := range strings.SplitSeq(u.EscapedPath(), "/") {
		if plain, err := url.PathUnescape(part); err == nil && looksSecret(plain) {
			f.take(plain, part)
		}
	}
}

var (
	// hint is in the name of what has a key in it.
	hint = regexp.MustCompile(`(?i)key|token|secret|passw|pwd|auth|header|cred|cookie|bearer`)
	// named is a value with a name before it.
	named = regexp.MustCompile(`^(-{0,2}[A-Za-z_][A-Za-z0-9_.-]*)[=:]\s*([^=\s].*)$`)
)

func (f *finder) arguments(args []string) {
	hinted := false
	for _, arg := range args {
		f.argument(arg, hinted)
		hinted = arg == "-H" || strings.HasPrefix(arg, "-") && !strings.ContainsAny(arg, "= ") && hint.MatchString(arg)
	}
}

// argument takes what may be a key in an argument. hinted says that the one
// before announced one.
func (f *finder) argument(arg string, hinted bool) {
	if f.isPath(arg) || strings.HasPrefix(arg, "-") && !strings.ContainsAny(arg, "=: ") {
		return
	}
	if m := named.FindStringSubmatch(arg); m != nil && !strings.Contains(arg, "://") {
		arg, hinted = m[2], hinted || hint.MatchString(m[1])
		if f.isPath(arg) {
			return
		}
	}
	if hinted {
		f.take(append(strings.Fields(arg), arg)...)
	}
	f.words(arg)
}

// words takes what may be a key in an argument that has many things in it, as
// a script or JSON.
func (f *finder) words(arg string) {
	hinted := false // the word before announced a key
	for _, word := range strings.FieldsFunc(arg, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("\"'`,;(){}[]<>", r) }) {
		if before, _, ok := strings.Cut(word, "://"); ok {
			f.address(word[strings.LastIndexByte(before, '=')+1:]) // as in --url=https://...
			hinted = false
			continue
		}
		if m := named.FindStringSubmatch(word); m != nil {
			if value := m[2]; !f.isPath(value) && (hint.MatchString(m[1]) || looksSecret(value)) {
				f.take(value)
			}
			hinted = false
			continue
		}
		if !f.isPath(word) && (hinted && len(word) >= minHinted || looksSecret(word)) {
			f.take(word)
		}
		hinted = hint.MatchString(word) || hinted && strings.Trim(word, ":=") == "" // a sign between the two
	}
}

// minHinted is for a word after one that sounds like a key, in a text that may be
// anything.
const minHinted = 8

func (f *finder) isPath(text string) bool {
	if text == "" || f.dir == "" && !filepath.IsAbs(text) {
		return false
	}
	if !filepath.IsAbs(text) {
		text = filepath.Join(f.dir, text)
	}
	_, err := os.Stat(text)
	return err == nil
}

// noKey is what else has letters and digits in it: a package, a host or a file.
var noKey = regexp.MustCompile(`^(@[\w.-]+/[\w.-]+(@[\w.^~+-]+)?|[\w.-]+@(latest|next|[\^~]?v?\d[\w.+-]*)|([a-z0-9-]{1,20}\.)+[a-z]{2,10}(:\d+)?)$`)

// looksSecret says whether a word looks as nobody would write it.
func looksSecret(word string) bool {
	const short, long = 8, 24
	if len(word) < short || noKey.MatchString(word) {
		return false
	}
	has := func(is func(rune) bool) bool { return strings.ContainsFunc(word, is) }
	return has(unicode.IsDigit) && has(unicode.IsLetter) || has(unicode.IsUpper) && has(unicode.IsLower) ||
		len(word) >= long && !strings.ContainsAny(word, "-_./ ")
}
