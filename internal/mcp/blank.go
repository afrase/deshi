package mcp

import (
	"cmp"
	"maps"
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

// ownWords are the blanks for what a server says of itself, where a word too many
// does harm: a server that is set to "read" may have a tool read_file.
type ownWords struct {
	// told is for what is only read. There what is called a key counts, and what is
	// too long for a mere setting.
	told blank
	// names is for the names and values that a call needs. There a word is none,
	// whatever it is called: a password may be "postgres", and so may a tool.
	names blank
}

func newOwnWords(config Config) ownWords {
	f := config.find()
	all := f.secrets()
	told := slices.DeleteFunc(slices.Clone(all), func(s string) bool { return !f.named[s] && len(s) < minUnnamed })
	names := slices.DeleteFunc(all, func(s string) bool { return f.named[s] && isWord(s) || !f.named[s] && !hasRandom(s) })
	return ownWords{blankOf(told, config.Clean), blankOf(names, config.Clean)}
}

const minUnnamed = 16

var words = regexp.MustCompile(`^[A-Za-z]+([_-][A-Za-z]+)*$`)

// isWord says whether a text is a word or two, as they are in names.
func isWord(text string) bool {
	return len(text) < minUnnamed && words.MatchString(text) && !looksSecret(text)
}

// hasRandom says whether there are letters and digits in a text in a row that is too
// long for a name with a number or a date.
func hasRandom(text string) bool {
	rows := strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	return slices.ContainsFunc(rows, func(row string) bool {
		return len(row) >= minUnnamed && strings.ContainsFunc(row, unicode.IsLetter) && strings.ContainsFunc(row, unicode.IsDigit)
	})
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

// schema takes secrets out of what was read from JSON, so that it can be written as
// JSON again. A number with one in it becomes a text.
func (o ownWords) schema(v any) any {
	switch v := v.(type) {
	case nil, bool:
		return v
	case string:
		return o.names.Replace(v)
	case []any:
		clean := make([]any, len(v))
		for i, one := range v {
			clean[i] = o.schema(one)
		}
		return clean
	case map[string]any:
		clean := make(map[string]any, len(v))
		// In order, or of two names that become the same another one would be left
		// each time.
		for _, name := range slices.Sorted(maps.Keys(v)) {
			if text, ok := v[name].(string); ok && (name == "description" || name == "title") {
				clean[name] = o.told.Replace(text)
				continue
			}
			clean[o.names.Replace(name)] = o.schema(v[name])
		}
		return clean
	default:
		if text := string(encode(v)); o.names.Replace(text) != text {
			return "***"
		}
		return v
	}
}

// minSecret is the size from which on a value is taken for a secret. A shorter
// one, as a 1 that turns something on, would make every text unreadable.
const minSecret = 4

// Hidden gives what no text may show, the longer ones first: Secrets, and what
// people type as a key into Headers, URL and Args. Nobody says which part of an
// address or an argument is one, so there it goes by the look and by the name
// before it. A word too many is a small harm.
func (c Config) Hidden() []string { return c.find().secrets() }

func (c Config) find() *finder {
	f := &finder{dir: c.Dir, named: map[string]bool{}}
	for _, secret := range c.Secrets {
		// Of one with several lines, as a private key, each stands for itself.
		f.take(slices.ContainsFunc(c.Env, func(e string) bool {
			name, value, _ := strings.Cut(e, "=")
			return value == secret && keyName.MatchString(name)
		}), append(strings.Split(secret, "\n"), secret)...)
		f.words(secret) // it may be an address with a password in it
	}
	for name, value := range c.Headers {
		// The server may repeat a key without the word before it.
		f.take(keyName.MatchString(name), append(strings.Fields(value), value)...)
	}
	f.address(c.URL)
	f.arguments(c.Args)
	return f
}

func (f *finder) secrets() []string {
	secrets := slices.DeleteFunc(slices.Clone(f.found), func(secret string) bool {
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
	named map[string]bool // those of them that something calls a key
}

// take takes in what may be keys. named says that something calls them so.
func (f *finder) take(named bool, secrets ...string) {
	f.found = append(f.found, secrets...)
	for _, secret := range secrets {
		f.named[secret] = f.named[secret] || named
	}
}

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
		f.take(true, password, secret)
	} else if u.User != nil {
		f.take(true, u.User.Username(), name) // some want their key there
	}
	for name, values := range u.Query() {
		for _, value := range values {
			f.take(keyName.MatchString(name), value, url.QueryEscape(value))
		}
	}
	for part := range strings.SplitSeq(u.EscapedPath(), "/") {
		if plain, err := url.PathUnescape(part); err == nil && looksSecret(plain) {
			f.take(false, plain, part)
		}
	}
}

var (
	// hint is in the name of what has a key in it.
	hint = regexp.MustCompile(`(?i)key|token|secret|passw|pwd|auth|header|cred|cookie|bearer`)
	// keyName is the name of a key itself. AUTH_PROVIDER, MAX_TOKENS or KEYSPACE are
	// none, and what they have may be a word that the server uses.
	keyName = regexp.MustCompile(`(?i)(key|token|secret|pass(w(or)?d|phrase)?|pwd|auth(orization)?|cred(ential)?s?|cookie|bearer)$`)
	// named is a value with a name before it.
	named = regexp.MustCompile(`^(-{0,2}[A-Za-z_][A-Za-z0-9_.-]*)[=:]\s*([^=\s].*)$`)
)

func (f *finder) arguments(args []string) {
	before := ""
	for _, arg := range args {
		f.argument(arg, before)
		before = ""
		if arg == "-H" || strings.HasPrefix(arg, "-") && !strings.ContainsAny(arg, "= ") && hint.MatchString(arg) {
			before = arg
		}
	}
}

// argument takes what may be a key in an argument. before is the one before if that
// announced one, or "".
func (f *finder) argument(arg, before string) {
	if f.isPath(arg) || strings.HasPrefix(arg, "-") && !strings.ContainsAny(arg, "=: ") {
		return
	}
	hinted, is := before != "", keyName.MatchString(before)
	if m := named.FindStringSubmatch(arg); m != nil && !strings.Contains(arg, "://") {
		arg, hinted, is = m[2], hinted || hint.MatchString(m[1]), is || keyName.MatchString(m[1])
		if f.isPath(arg) {
			return
		}
	}
	if hinted {
		f.take(is, append(strings.Fields(arg), arg)...)
	}
	f.words(arg)
}

// words takes what may be a key in an argument that has many things in it, as
// a script or JSON.
func (f *finder) words(arg string) {
	before := "" // the word that announced a key
	for _, word := range strings.FieldsFunc(arg, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("\"'`,;(){}[]<>", r) }) {
		if address, _, ok := strings.Cut(word, "://"); ok {
			f.address(word[strings.LastIndexByte(address, '=')+1:]) // as in --url=https://...
			before = ""
			continue
		}
		if m := named.FindStringSubmatch(word); m != nil {
			if value := m[2]; !f.isPath(value) && (hint.MatchString(m[1]) || looksSecret(value)) {
				f.take(keyName.MatchString(m[1]), value)
			}
			before = ""
			continue
		}
		if hinted := before != "" && len(word) >= minHinted; !f.isPath(word) && (hinted || looksSecret(word)) {
			f.take(hinted && keyName.MatchString(before), word)
		}
		if hint.MatchString(word) {
			before = strings.TrimRight(word, ":=")
		} else if strings.Trim(word, ":=") != "" { // and no sign between the two
			before = ""
		}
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
