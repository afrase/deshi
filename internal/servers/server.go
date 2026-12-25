// Package servers keeps where the user's MCP servers are: in a file of the
// harness's own, and in the .mcp.json of a project, which other agents use too.
// It starts none and speaks to none.
package servers

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Kind is how a server is reached.
type Kind string

// The kinds, as "type" has them in the files.
const (
	Local  Kind = "stdio" // a program that is started here
	Remote Kind = "http"  // an address
)

// Server is where a server is, as it was written down. Until Fill it has
// ${NAME} where a variable's value belongs, so it can be shown, but for the
// values of Env and Headers: people type keys there too.
type Server struct {
	Name   string
	Source string // the file that it is from; Save ignores it
	Kind   Kind

	Command string // of a Local one
	Args    []string
	Env     map[string]string // added to the environment

	URL     string // of a Remote one
	Headers map[string]string
	OAuth   OAuth // what a sign-in needs to know, if it can't find it out

	Off     bool          // it is turned off, by the user or in the file
	Timeout time.Duration // the longest silence in a call; 0 is the default
	// Err says all that keeps the server from being used, and never quotes a value.
	// Then the name may be anything, and Kind is "" if nobody knows it. The other
	// fields have what could be read, a number where a text belongs as that text.
	Err error

	filled []string        // the values of variables that Fill has put in
	entry  json.RawMessage // what it was read from
}

// Entry is the JSON object that the server was read from, with the fields that
// aren't known here, or nil if it is of no file. It may have keys in it, as the
// file does.
func (s Server) Entry() json.RawMessage {
	var b bytes.Buffer
	if json.Indent(&b, s.entry, "", "  ") != nil {
		return nil
	}
	return b.Bytes()
}

// OAuth is what the user says of the sign-in to a Remote server. Most servers
// need none of it. The names in the files are those that other agents use too,
// but for the secret, which those keep elsewhere.
type OAuth struct {
	ClientID     string // of a client that the user has registered there by hand
	ClientSecret string // its secret, if it has one; best as ${NAME}
	CallbackPort int    // where the browser comes back to; 0 is any free port
	MetadataURL  string // of the authorization server, in place of what the server says
	Scopes       string // what to ask for, with spaces between; "" is what the server says
}

// maxTimeout is as long as any call may take.
const maxTimeout = time.Hour

var errTimeout = fmt.Errorf("its timeout has to be between 0 and %.0f, in seconds", maxTimeout.Seconds())

var (
	nameForm     = regexp.MustCompile(`^[A-Za-z0-9_]([A-Za-z0-9 ._-]{0,62}[A-Za-z0-9._-])?$`)
	headerForm   = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]+$")
	variableForm = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(:-[^}]*)?\}`)
)

// checkName refuses what would look like something else in a note to the model.
func (s *Store) checkName(name string) error {
	if !nameForm.MatchString(name) {
		return fmt.Errorf("%q can't be a server's name: it takes up to 64 letters, digits, dashes, underscores, dots and spaces, and begins with a letter, a digit or an underscore", start(name))
	}
	if slices.Contains(s.reserved, folded(name)) {
		return fmt.Errorf("the name %q is taken by the program itself: give the server another one", name)
	}
	return nil
}

var separators = strings.NewReplacer("-", "", "_", "", ".", "", " ", "")

// folded is the same for names that people and models would take for one.
func folded(name string) string { return separators.Replace(strings.ToLower(name)) }

// Runs says whether a server that was started as s is what other asks for too. A
// timeout is only for those who wait for it.
func (s Server) Runs(other Server) bool {
	return s.Name == other.Name && s.Source == other.Source && s.Kind == other.Kind && s.Off == other.Off &&
		s.Command == other.Command && slices.Equal(s.Args, other.Args) && maps.Equal(s.Env, other.Env) &&
		s.URL == other.URL && maps.Equal(s.Headers, other.Headers) && s.OAuth == other.OAuth && s.Err == nil && other.Err == nil
}

// Alike says whether two names differ in no more than their case and their
// separators, so that people and models would take one for the other.
func Alike(a, b string) bool { return folded(a) == folded(b) }

// start keeps a text of a file short enough for an error.
func start(text string) string {
	const most = 40
	if len(text) <= most {
		return text
	}
	return strings.ToValidUTF8(text[:most], "") + "..."
}

// check says what is wrong with a server, but not of its name.
func (s Server) check() error {
	switch {
	case s.Err != nil:
		return s.Err
	case s.Timeout < 0 || s.Timeout > maxTimeout:
		return errTimeout
	}
	switch s.Kind {
	case Local:
		return s.checkLocal()
	case Remote:
		return s.checkRemote()
	default:
		return fmt.Errorf("the type %q is not known: it is %q or %q", start(string(s.Kind)), Local, Remote)
	}
}

func (s Server) checkLocal() error {
	if strings.TrimSpace(s.Command) == "" {
		return errors.New("it has no command")
	}
	if strings.ContainsRune(s.Command, 0) || slices.ContainsFunc(s.Args, hasNull) {
		return errors.New("the command or an argument has a null character in it")
	}
	for name, value := range s.Env {
		if name == "" || strings.ContainsAny(name, "=\x00") {
			return fmt.Errorf("%q in env can't be a variable's name", start(name))
		}
		if hasNull(value) {
			return fmt.Errorf("the value of %s in env has a null character in it", start(name))
		}
	}
	return nil
}

func hasNull(text string) bool { return strings.ContainsRune(text, 0) }

func (s Server) checkRemote() error {
	if strings.TrimSpace(s.URL) == "" {
		return errors.New("it has no url")
	}
	if !variableForm.MatchString(s.URL) { // else Fill has to say it
		if _, err := s.address(); err != nil {
			return err
		}
	}
	for name, value := range s.Headers {
		if !headerForm.MatchString(name) {
			return fmt.Errorf("%q can't be a header's name", start(name))
		}
		if strings.ContainsFunc(value, func(r rune) bool { return unicode.IsControl(r) && r != '\t' }) {
			return fmt.Errorf("the value of the header %s has a line break or another control character in it", start(name))
		}
	}
	return s.OAuth.check()
}

func (o *OAuth) check() error {
	const most = 1<<16 - 1
	if o.CallbackPort < 0 || o.CallbackPort > most {
		return fmt.Errorf("the %s in its %s has to be between 1 and %d", fieldPort, fieldOAuth, most)
	}
	if o.ClientID == "" && o.ClientSecret != "" {
		return fmt.Errorf("its %s has a %s without a %s", fieldOAuth, fieldSecret, fieldClient)
	}
	for _, f := range o.texts() {
		if strings.ContainsFunc(*f.value, unicode.IsControl) {
			return fmt.Errorf("the %s in its %s has a line break or another control character in it", f.name, fieldOAuth)
		}
	}
	return nil
}

type oauthText struct {
	name  string // in a file
	value *string
}

// texts gives the fields that are texts, to read or to change.
func (o *OAuth) texts() []oauthText {
	return []oauthText{{fieldClient, &o.ClientID}, {fieldSecret, &o.ClientSecret}, {fieldMetadata, &o.MetadataURL}, {fieldScopes, &o.Scopes}}
}

// SignsIn says whether the user can sign in to a server in the browser. One with
// a key of the user's own in its headers takes that.
func (s Server) SignsIn() bool {
	if s.Kind != Remote {
		return false
	}
	for name := range s.Headers {
		if strings.EqualFold(name, "Authorization") {
			return false
		}
	}
	return true
}

// address reads the url. An error doesn't quote it, since there may be a key in
// it.
func (s Server) address() (*url.URL, error) {
	u, err := url.Parse(s.URL)
	switch {
	case err != nil:
		return nil, errors.New("the url can't be read")
	case u.Scheme != "http" && u.Scheme != "https", u.Hostname() == "":
		return nil, errors.New("the url has to begin with https:// or http:// and a host")
	}
	return u, nil
}

// Fill puts the values of variables in their places: ${NAME}, and
// ${NAME:-this} for one that may be missing. env has them as "NAME=value", and
// the last of two counts. An empty one is there. A server that needs one that
// is missing can't be used, and the error has the names of all of those.
//
// A key in an argument can be seen by every program on the machine. So it is
// better off in Env.
func (s Server) Fill(env []string) (Server, error) {
	if s.Err != nil {
		return s, s.Err
	}
	f := filler{env: env}
	s = s.with(f.fill)
	s.filled = f.used
	if err := f.unset(); err != nil {
		return s, err
	}
	// What was filled in isn't filled again, also if it looks like a variable.
	if s.Kind == Remote {
		if _, err := s.address(); err != nil {
			return s, err
		}
	}
	return s, s.check()
}

// with gives the server with each text that may have a variable in it as change
// makes it.
func (s Server) with(change func(string) string) Server {
	s.Command, s.URL = change(s.Command), change(s.URL)
	s.Args = slices.Clone(s.Args)
	for i, arg := range s.Args {
		s.Args[i] = change(arg)
	}
	all := func(values map[string]string) map[string]string {
		values = maps.Clone(values)
		for name, value := range values {
			values[name] = change(value)
		}
		return values
	}
	s.Env, s.Headers = all(s.Env), all(s.Headers)
	for _, text := range s.OAuth.texts() {
		*text.value = change(*text.value)
	}
	return s
}

// Variables gives the names of all variables whose values Fill puts into the
// server, in order, also of those that may be missing. A search in the text of
// Entry can miss some: JSON has more than one way to write a character.
func (s Server) Variables() []string {
	var names []string
	s.with(func(text string) string {
		for _, m := range variableForm.FindAllStringSubmatch(text, -1) {
			names = append(names, m[1])
		}
		return text
	})
	slices.Sort(names)
	return slices.Compact(names)
}

// FillURL is Fill for the url alone, which is all that Account needs. So it works
// also if something else in the entry is missing or wrong.
func (s Server) FillURL(env []string) (Server, error) {
	f := filler{env: env}
	s.URL = f.fill(s.URL)
	s.filled = f.used
	if err := f.unset(); err != nil {
		return s, err
	}
	_, err := s.address()
	return s, err
}

type filler struct {
	env     []string
	used    []string // values
	missing []string // names
}

// unset is the error over the variables that are missing.
func (f *filler) unset() error {
	slices.Sort(f.missing)
	switch names := slices.Compact(f.missing); len(names) {
	case 0:
		return nil
	case 1:
		return fmt.Errorf("the variable %s is not set", names[0])
	default:
		return fmt.Errorf("the variables %s are not set", strings.Join(names, ", "))
	}
}

func (f *filler) fill(text string) string {
	return variableForm.ReplaceAllStringFunc(text, func(place string) string {
		m := variableForm.FindStringSubmatch(place)
		for _, e := range slices.Backward(f.env) {
			if value, ok := strings.CutPrefix(e, m[1]+"="); ok {
				f.used = append(f.used, value)
				return value
			}
		}
		instead, ok := strings.CutPrefix(m[2], ":-")
		if !ok {
			f.missing = append(f.missing, m[1])
			return place
		}
		return instead
	})
}

// Secrets gives what may be a key in a server that was filled, beside its
// headers and what is typed in its url: the values of Env, the secret of a
// client, and the value of each variable that was put in somewhere. Nobody says which are keys. A folder isn't one, and
// an error without its paths would help nobody.
func (s Server) Secrets() []string {
	secrets := append(slices.Clone(s.filled), s.OAuth.ClientSecret)
	for _, value := range s.Env {
		secrets = append(secrets, value)
	}
	secrets = slices.DeleteFunc(secrets, func(value string) bool { return value == "" || isPath(value) })
	slices.Sort(secrets)
	return slices.Compact(secrets)
}

// Together gives the servers for a chat in a project: the user's own and the
// project's. Of two with one name the project's counts, all of it, unless it
// can't be used. So whoever wants the user's consent for a project's servers has
// to leave the others out before.
func Together(own, project []Server) []Server {
	var all []Server
	for _, s := range own {
		if !slices.ContainsFunc(project, func(p Server) bool { return p.Name == s.Name && p.Err == nil }) {
			all = append(all, s)
		}
	}
	for _, p := range project {
		if p.Err == nil || !slices.ContainsFunc(all, func(s Server) bool { return s.Name == p.Name }) {
			all = append(all, p)
		}
	}
	slices.SortStableFunc(all, func(a, b Server) int { return cmp.Compare(a.Name, b.Name) })
	return all
}

func isPath(value string) bool {
	if !filepath.IsAbs(value) {
		return false
	}
	_, err := os.Stat(value)
	return err == nil
}
