// Package connect keeps the user's connections and the models each server
// has named, as two files in the harness's folder. The keys are elsewhere:
// see Keys.
package connect

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// API is a way to speak to a server.
type API string

// The three APIs.
const (
	Messages  API = "messages"  // Anthropic Messages
	Responses API = "responses" // OpenAI Responses
	Chat      API = "chat"      // OpenAI Chat Completions
)

// Connection is a server and how to use it.
type Connection struct {
	Name    string
	BaseURL string
	// API is the one that the user wants for all models. "" leaves it to what is
	// known of each.
	API    API
	KeyEnv string // a variable to take the key from instead of the system's store
	HasKey bool   // a key is stored for this address; Save ignores it
	// Account is the kind of account that the user signs in to in place of a key, ""
	// for none. See Harness.SignInChatGPT.
	Account string
	// Headers are added to each request, in place of one of the same name. An
	// empty value removes that. ${NAME} stands for a variable, and
	// ${DESHI_SESSION} for the chat's id: a header with it is left out of a
	// request that is of no chat. All requests of a chat have its id as
	// X-Session-Id already.
	Headers map[string]string
	// Extra has an object for an API, which is merged into the body of each of
	// its requests. null removes a field. Those that carry the chat can't be there.
	Extra     map[API]json.RawMessage
	Reasoning string            // Chat Completions: the field to send reasoning back in; "" is where it came from, and "none" nowhere
	Cache     Cache             // cache duration; "" leaves it to the program on Messages and the server elsewhere
	Silence   time.Duration     // no byte for this long is a break; 0 is the default
	Limits    map[string]Limits // by model id, as the user typed them
	Models    map[string]Said   // by model id, what else the user says of them

	old bool   // an older version made it, for the only API that it had
	rev string // as in the file when it was read; Save ignores it
}

// Limits are what is known of a model's size, in tokens. 0 is unknown.
type Limits struct {
	Window int64 `json:"window,omitempty"`
	Output int64 `json:"output,omitempty"`
}

// Said is what the user says of a model. It comes before all that a server says.
type Said struct {
	Prices   *Prices  `json:"prices,omitempty"`
	API      API      `json:"api,omitempty"`
	Efforts  []string `json:"efforts,omitempty"`   // more than those that are known otherwise
	NoEffort bool     `json:"no_effort,omitempty"` // it takes none at all
}

// Model is a model that a connection has.
type Model struct {
	ID, Name string
	Limits   Limits
	// LimitsFrom is who gave the window. Where nobody else does, the longest reply may
	// be from the public list beside it.
	LimitsFrom Source
	API        API // the one that it is asked over
	APIFrom    Source
	APIs       []API // that the server says it can be asked with; nil: it doesn't say
	Adaptive   *bool // whether it takes adaptive thinking; nil if the server doesn't say
	// Efforts are in the order in which they were given. nil is unknown, and an
	// empty list says that the model takes none. A level that was refused is no
	// longer among them.
	Efforts     []string
	EffortsFrom Source
	Prices      *Prices // that the server lists; nil: it doesn't
}

// Source is who said something of a model.
type Source string

// The sources.
const (
	FromNobody  Source = ""        // an API is a guess then, and an effort can only be typed
	FromUser    Source = "user"    // of efforts: and nobody else
	FromServer  Source = "server"  // in what it says of its models
	FromRefusal Source = "refusal" // of something else, as another effort
	FromCatalog Source = "catalog" // the public list says so
	FromOthers  Source = "others"  // of efforts: only what most models take, which nobody has confirmed for this one
)

// Address is where the API's paths begin, without a slash at its end.
func (c Connection) Address() string { return strings.TrimRight(c.BaseURL, "/") }

// chatFields are those of a request that carry the chat. The log alone says what is
// in them, so no setting may.
var chatFields = map[API][]string{
	Messages:  {"model", "stream", "messages", "system", "tools"},
	Responses: {"model", "stream", "input", "instructions", "tools"},
	Chat:      {"model", "stream", "messages", "tools"},
}

// overMessages says whether nothing but Anthropic's API was or is used here.
func (c Connection) overMessages() bool { return c.old || c.API == Messages }

var (
	nameForm     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	variableForm = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// check says what is wrong with a connection. It doesn't quote a field in
// which somebody may have pasted a key.
func (c Connection) check() error {
	if !nameForm.MatchString(c.Name) {
		return fmt.Errorf("%q can't be a connection's name: it takes up to 64 letters, digits, dots, dashes and underscores, and begins with a letter or a digit", c.Name)
	}
	if err := cmp.Or(c.API.check(), c.Cache.Check()); err != nil {
		return err
	}
	if _, err := c.origin(); err != nil {
		return err
	}
	if c.KeyEnv != "" && !variableForm.MatchString(c.KeyEnv) {
		return errors.New("the key's variable has to be the name of an environment variable, not the key")
	}
	// A custom name must leave the assistant message intact, including
	// fields passed back in the server's own JSON.
	switch c.Reasoning {
	case "role", "content", "name", "refusal", "tool_calls", "tool_call_id", "function_call", "audio", "annotations":
		return errors.New("the reasoning field can't be a standard Chat Completions message field")
	}
	for api, extra := range c.Extra {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(extra, &fields); err != nil || fields == nil {
			return errors.New("the extra fields are not a JSON object")
		}
		if err := api.check(); err != nil || api == "" {
			return errors.New("the extra fields are not given for a known API: messages, responses or chat")
		}
		for _, name := range chatFields[api] {
			if _, ok := fields[name]; ok {
				return fmt.Errorf("the extra fields for %s can't have %q, which only deshi itself may set", api, name)
			}
		}
	}
	if c.Silence < 0 {
		return errors.New("the longest silence can't be below zero")
	}
	for id, l := range c.Limits {
		if id == "" {
			return errors.New("there are limits for a model without an id")
		}
		if l.Window < 0 || l.Output < 0 {
			return fmt.Errorf("the model %q: a limit can't be below zero", id)
		}
	}
	for id, m := range c.Models {
		if id == "" {
			return errors.New("something is said of a model without an id")
		}
		if err := m.check(); err != nil {
			return fmt.Errorf("the model %q: %w", id, err)
		}
	}
	return nil
}

func (m Said) check() error {
	if err := m.Prices.Check(); err != nil {
		return err
	}
	if err := m.API.check(); err != nil {
		return err
	}
	if m.NoEffort && len(m.Efforts) > 0 {
		return errors.New("no_effort says that it takes none, and there is a list of efforts beside it: only one of the two can be right")
	}
	for i, e := range m.Efforts {
		switch {
		case e == "":
			return fmt.Errorf("effort %d of its list is empty", i+1)
		case len(e) > maxEffort:
			return fmt.Errorf("effort %d of its list is longer than %d bytes", i+1, maxEffort)
		case strings.ContainsFunc(e, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }):
			return fmt.Errorf("effort %d of its list has a space or a control character in it: it has to be one word", i+1)
		}
	}
	return nil
}

// maxEffort is far longer than any word for one.
const maxEffort = 64

// check takes "" too, for an API that is left open.
func (a API) check() error {
	switch a {
	case "", Messages, Responses, Chat:
		return nil
	default:
		return fmt.Errorf("the API %q is not known: it is messages, responses or chat", a)
	}
}

// origin is the scheme, host and port that a key goes to. The scheme
// counts, so that a key that was given for https never goes out in the
// clear.
func (c Connection) origin() (string, error) {
	u, err := url.Parse(c.Address())
	switch {
	case c.BaseURL == "":
		return "", errors.New("it needs the address of a server")
	case err != nil:
		return "", errors.New("the address can't be read") // the error would quote it
	case u.Scheme != "http" && u.Scheme != "https", u.Hostname() == "":
		return "", errors.New("the address has to begin with https:// or http:// and a host")
	case u.User != nil:
		return "", errors.New("the address can't have a user or a password in it: use the key, or a header")
	case strings.ContainsAny(c.BaseURL, "?#"):
		return "", errors.New("the address can't have a ? or a # in it")
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	return u.Scheme + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port), nil
}
