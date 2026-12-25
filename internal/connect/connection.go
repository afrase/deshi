// Package connect keeps the user's connections and the models each server
// has named, as two files in the harness's folder. The keys are elsewhere:
// see Keys.
package connect

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
	"time"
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
	API     API
	BaseURL string // "" is the vendor's own
	KeyEnv  string // a variable to take the key from instead of the system's store
	HasKey  bool   // a key is stored for this address; Save ignores it
	// Headers are added to each request, in place of one of the same name. An
	// empty value removes that. ${NAME} stands for a variable, and
	// ${DESHI_SESSION} for the chat's id: a header with it is left out of a
	// request that is of no chat. All requests of a chat have its id as
	// X-Session-Id already, unless they go to the API vendor's own address.
	Headers   map[string]string
	Extra     json.RawMessage   // an object, merged into each request's body; null removes a field
	Reasoning string            // Chat Completions: the field to send reasoning back in; "" for none
	Silence   time.Duration     // no byte for this long is a break; 0 is the default
	Limits    map[string]Limits // by model id, as the user typed them
}

// Limits are what is known of a model's size, in tokens. 0 is unknown.
type Limits struct {
	Window int64 `json:"window,omitempty"`
	Output int64 `json:"output,omitempty"`
}

// Model is a model that a connection has.
type Model struct {
	ID, Name string
	Limits   Limits
	Adaptive *bool    // whether it takes adaptive thinking; nil if the server doesn't say
	Efforts  []string // the weakest first; nil is unknown
	Listed   bool     // the server gave Efforts. If not, they are all that its API has, less what it refused
}

// Address is where the API's paths begin, without a slash at its end.
func (c Connection) Address() string {
	switch {
	case c.BaseURL != "":
		return strings.TrimRight(c.BaseURL, "/")
	case c.API == Messages:
		return "https://api.anthropic.com"
	default:
		return "https://api.openai.com/v1"
	}
}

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
	switch c.API {
	case Messages, Responses, Chat:
	default:
		return fmt.Errorf("the API %q is not known: it is messages, responses or chat", c.API)
	}
	if _, err := c.origin(); err != nil {
		return err
	}
	if c.KeyEnv != "" && !variableForm.MatchString(c.KeyEnv) {
		return errors.New("the key's variable has to be the name of an environment variable, not the key")
	}
	if len(c.Extra) > 0 {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(c.Extra, &fields); err != nil || fields == nil {
			return errors.New("the extra fields are not a JSON object")
		}
	}
	if c.Silence < 0 {
		return errors.New("the longest silence can't be below zero")
	}
	for id, l := range c.Limits {
		if id == "" || l.Window < 0 || l.Output < 0 {
			return fmt.Errorf("the limits of the model %q are not usable", id)
		}
	}
	return nil
}

// origin is the scheme, host and port that a key goes to. The scheme
// counts, so that a key that was given for https never goes out in the
// clear.
func (c Connection) origin() (string, error) {
	u, err := url.Parse(c.Address())
	switch {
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
