package api

import (
	"cmp"
	"encoding/json"
	"fmt"
	"html"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/afrase/deshi/internal/orderedjson"
)

// Kind says what went wrong with a request, in a word to act on.
type Kind string

// The kinds of an Error.
const (
	NoKey       Kind = "no key"      // a header needs what isn't there; nothing was sent
	KeyStore    Kind = "key store"   // the system's store didn't give the key; nothing was sent
	KeyRefused  Kind = "key refused" // it is wrong or was revoked
	NoMoney     Kind = "no money"    // credit or a spending limit is used up
	NotAllowed  Kind = "not allowed"
	NotFound    Kind = "not found" // no such model or address
	TooBig      Kind = "too big"   // the server says so; a 400 without a code is Refused
	Refused     Kind = "refused"   // something in the request is wrong
	RateLimit   Kind = "rate limit"
	Overloaded  Kind = "overloaded"
	ServerError Kind = "server error"
	Broken      Kind = "broken"      // the connection dropped, went silent or gave half a reply
	Unreachable Kind = "unreachable" // there was no connection
	Certificate Kind = "certificate"
)

// Error is why a request got no reply. It never has a key in it.
type Error struct {
	Kind       Kind
	Status     int           // 0 if none came, or if the error came inside a reply
	Code       string        // the server's code or, if it gave none, its type of error
	Param      string        // the field of the request that the server names; "" for none
	Message    string        // the server's words, at most 2 KB
	RequestID  string        // the server's id of the request
	RetryAfter time.Duration // how long the server says to wait; 0 if it doesn't
	NoRetry    bool          // trying again is no use, whatever the kind
}

func (e *Error) Error() string {
	s := string(e.Kind)
	if e.Status != 0 {
		s += fmt.Sprintf(" (%d)", e.Status)
	}
	if e.Message != "" {
		s += ": " + e.Message
	}
	return s
}

// codes says more than a status does, so they are looked at first. They are
// those of all APIs, since a gateway may answer in the form of another one.
var codes = map[string]Kind{
	"context_length_exceeded":           TooBig,
	"enforced_spend_limit_reached":      NoMoney,
	"credit_balance_exhausted":          NoMoney,
	"insufficient_quota":                NoMoney,
	"organization_spend_limit_exceeded": NoMoney,
	"project_spend_limit_exceeded":      NoMoney,
	"api_key_spend_limit_exceeded":      NoMoney,
	"organization_usage_limit_exceeded": NoMoney,
	"slow_down":                         RateLimit,
	"rate_limit_exceeded":               RateLimit,
	"server_is_overloaded":              Overloaded,
	"capacity_exceeded":                 Overloaded,
	"model_not_found":                   NotFound,
	"bio_policy":                        NotAllowed,
	"misalignment_policy_violation":     NotAllowed,
}

// types stand for the status of an error that came inside a reply. Beside a
// status they are no help: one type is used for several. The code of an error
// may be one of these words too.
var types = map[string]Kind{
	"invalid_request_error": Refused,
	"authentication_error":  KeyRefused,
	"billing_error":         NoMoney,
	"permission_error":      NotAllowed,
	"not_found_error":       NotFound,
	"request_too_large":     TooBig,
	"rate_limit_error":      RateLimit,
	"overloaded_error":      Overloaded,
	"capacity_exceeded":     Overloaded,
	"api_error":             ServerError,
	"timeout_error":         ServerError,
	"conflict_error":        ServerError,

	"insufficient_quota":        NoMoney,
	"service_unavailable_error": Overloaded,
	"server_error":              ServerError,
	"invalid_prompt":            Refused,
	"invalid_encrypted_content": Refused,
	"unsupported_value":         Refused,
	"unsupported_parameter":     Refused,
	"unknown_parameter":         Refused,
}

func kindOf(status int, f failure) Kind {
	if kind, ok := codes[f.code]; ok {
		return kind
	}
	if status < 300 {
		for _, word := range []string{f.code, f.typ} {
			if kind, ok := types[word]; ok {
				return kind
			}
		}
		if strings.Contains(f.code, "image") { // a dozen codes for one that can't be used
			return Refused
		}
		if status = f.status; status == 0 {
			return Broken
		}
	}
	switch status {
	case http.StatusUnauthorized:
		return KeyRefused
	case http.StatusPaymentRequired:
		return NoMoney
	case http.StatusForbidden:
		return NotAllowed
	case http.StatusNotFound:
		return NotFound
	case http.StatusRequestEntityTooLarge:
		return TooBig
	case http.StatusTooManyRequests:
		return RateLimit
	case http.StatusRequestTimeout, http.StatusConflict:
		return ServerError
	case http.StatusServiceUnavailable, 529:
		return Overloaded
	}
	switch {
	case status >= 500:
		return ServerError
	case status < 400: // it is somewhere else
		return NotFound
	default:
		return Refused
	}
}

// failure is the body of an error, in the forms that are known.
type failure struct {
	code, typ, param, message, requestID string

	status int // that the body names; 0 for none
}

// said is an error in a body.
type said struct {
	Type, Message, Param string

	Code    json.RawMessage // words, or a status as a number or in quotes
	Details struct {
		ErrorCode string `json:"error_code"`
	}
}

// readFailure takes what it can. The body may be another server's, a web
// page, or cut off.
func readFailure(body []byte) failure {
	var outer struct {
		said

		Error     json.RawMessage
		RequestID string `json:"request_id"`
		Response  *struct{ Error said }
	}
	// A field of another type than expected is left empty, no more.
	_ = json.Unmarshal(body, &outer)
	inner := outer.said // {"type": "error", "code": ...}, as an event of a reply
	if len(outer.Error) > 0 && string(outer.Error) != "null" {
		inner = said{}
		_ = json.Unmarshal(outer.Error, &inner)
	} else if outer.Response != nil {
		inner = outer.Response.Error
	}
	f := failure{
		code: cmp.Or(inner.Details.ErrorCode, words(inner.Code)), typ: named(inner.Type), param: named(inner.Param),
		message: cmp.Or(inner.Message, outer.Message), requestID: outer.RequestID,
	}
	if n, err := strconv.Atoi(f.code); err == nil {
		f.code = ""
		if n >= 400 && n < 600 {
			f.status = n
		}
	}
	if f.typ == "error" { // any event of an error has this type
		f.typ = ""
	}
	if f.message == "" {
		_ = json.Unmarshal(outer.Error, &f.message) // {"error": "words"}
	}
	if f.message == "" && outer.Response != nil { // which is the whole reply
		f.message = "the reply failed, and the server didn't say why"
	}
	if f.message == "" {
		f.message = plain(body)
	}
	return f
}

// words gives a JSON text or number as it reads, "" for all else.
func words(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return named(s)
	}
	var n json.Number
	_ = json.Unmarshal(raw, &n) // else it is no code
	return n.String()
}

// named leaves out what a program in Python writes for nothing.
func named(s string) string {
	if s == "None" {
		return ""
	}
	return s
}

var pageTitle = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)

// plain gives a body of no known form as text.
func plain(body []byte) string {
	if title := pageTitle.FindSubmatch(body); title != nil {
		return html.UnescapeString(string(title[1]))
	}
	// Written anew, JSON has no needless escapes, which could hide a key.
	var v any
	if json.Unmarshal(body, &v) == nil {
		if anew, err := orderedjson.Encode(v); err == nil {
			return string(anew)
		}
	}
	return string(body)
}

const maxMessage = 2 << 10

// short cuts text to 2 KB.
func short(s string) string {
	s = strings.TrimSpace(strings.ToValidUTF8(s, "\uFFFD"))
	if len(s) <= maxMessage {
		return s
	}
	end := maxMessage - len("...")
	for !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + "..."
}

// retryAfter reads how long a server says to wait.
func retryAfter(h http.Header) time.Duration {
	if d, ok := number(h.Get("Retry-After-Ms"), time.Millisecond); ok {
		return d
	}
	value := h.Get("Retry-After")
	if d, ok := number(value, time.Second); ok {
		return d
	}
	at, err := http.ParseTime(value)
	if err != nil {
		return 0
	}
	now, err := http.ParseTime(h.Get("Date")) // by the clock that set the time
	if err != nil {
		now = time.Now()
	}
	return max(0, at.Sub(now))
}

func number(s string, unit time.Duration) (time.Duration, bool) {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || f < 0 {
		return 0, false
	}
	const century = 100 * 365 * 24 * time.Hour // so that it fits a Duration
	return time.Duration(min(f*float64(unit), float64(century))), true
}
