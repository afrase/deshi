package deshi

import (
	"cmp"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/afrase/deshi/internal/log"
)

// Nobody may have said over which API a server takes a model. Then the chat
// itself goes out over the likeliest one, and nothing is ever sent just to find
// out. If the server refuses the API, the same chat goes out over the next. That
// costs nothing, since a refused request has no tokens, and what answered is kept
// for the model.

// move changes an attempt to the next API after a failure that says that the
// server doesn't take the model over this one. It says no if the failure is about
// something else, if the user has chosen the API, or if none is left.
func (h *Harness) move(c Connection, a *attempt, failure *log.Error) bool {
	if !a.refusesAPI(failure) {
		return false
	}
	l, err := h.listing(c)
	if err != nil {
		return false // the failure says more than that
	}
	apis, from := l.APIsFor(c, a.options.Model)
	if from == FromUser {
		return false
	}
	if a.first == nil {
		first := *failure
		a.first = &first
	}
	a.refusedBy = append(a.refusedBy, API(a.options.API))
	for _, next := range apis {
		if slices.Contains(a.refusedBy, next) {
			continue
		}
		pick := Options{Connection: a.logged.Connection, Model: a.logged.Model, Effort: a.logged.Effort}
		start := h.optionsFor(c, l, pick, next)
		moved := start
		moved.Moved = fmt.Sprintf("%s: %s", a.refusedBy[0], errorOf(a.first))
		*a = attempt{options: moved, logged: a.logged, start: start, refusedBy: a.refusedBy, first: a.first}
		return true
	}
	a.nowhere = true
	return false
}

// moved gives the options with another API than the log has, for the chat to be
// built as if they stood there: they say whose earlier replies go back whole.
func (a *attempt) moved() []log.Body {
	if a.options.API == a.logged.API {
		return nil
	}
	return []log.Body{a.options}
}

// unanswered gives the failure that a turn ends with. If it was the API, the
// first refusal says the most: the server may not have the others at all.
func (h *Harness) unanswered(c Connection, a *attempt, failure *log.Error) *log.Error {
	if !a.refusesAPI(failure) {
		return failure
	}
	said, note := *failure, fmt.Sprintf("the API %s is chosen for it", a.options.API)
	if a.nowhere {
		said = *a.first
		note = fmt.Sprintf("it was asked over %s, and the API can be chosen for the model or the connection", joined(", ", names(a.refusedBy)...))
	} else if chosen := cmp.Or(c.Models[a.options.Model].API, c.API); chosen == "" {
		return failure
	}
	said.Message = strings.TrimSpace(said.Message + " (" + note + ")")
	return &said
}

func names(apis []API) []string {
	all := make([]string, len(apis))
	for i, a := range apis {
		all[i] = string(a)
	}
	return all
}

var (
	link = regexp.MustCompile(`https?://\S+`)
	// named is how a server names an API: by its path or its name.
	named = map[API]*regexp.Regexp{
		APIResponses: regexp.MustCompile(`/responses\b|\bresponses (api|endpoint)`),
		APIMessages:  regexp.MustCompile(`/messages\b|\bmessages (api|endpoint)`),
		APIChat:      regexp.MustCompile(`/chat/completions\b|\bchat[ _-]?completions?\b`),
	}
	unsupported = regexp.MustCompile(`support|available|allowed|enabled`)
	// noModel is how servers that answer 400 say that they don't have a model. What
	// isn't supported "on this model" is something else.
	noModel = regexp.MustCompile(`(unknown|invalid|no such|unsupported|unrecognized|not a valid) model\b|` +
		`\bmodel\W+(\w+\W+)?((is|was) )?(not found|not supported|not available|unavailable|unsupported|does not exist|doesn't exist|unknown|not a valid|not enabled)`)
)

// refusesAPI says whether a failure means that the server hasn't this API, or not
// for this model. A field that it doesn't take is no such reason, unless it sends
// us to another API for it.
func (a *attempt) refusesAPI(failure *log.Error) bool {
	missing := ErrorKind(failure.Kind) == KindNotFound
	switch {
	case a.begun || !missing && ErrorKind(failure.Kind) != KindRefused:
		return false
	case failure.Status == 0 && failure.Code == "": // no server has said it
		return false
	case !slices.Contains([]int{0, http.StatusOK, http.StatusBadRequest, http.StatusNotFound, http.StatusMethodNotAllowed}, failure.Status):
		return false
	}
	words := a.words(failure.Message)
	for api, name := range named {
		if string(api) != a.options.API && name.MatchString(words) {
			return true
		}
	}
	if a.namesAField(failure) {
		return false
	}
	return missing || failure.Status == http.StatusMethodNotAllowed || failure.Param == "model" || noModel.MatchString(words) ||
		named[API(a.options.API)].MatchString(words) && unsupported.MatchString(words)
}

// words are those of a failure without the model's name, which may have any word
// in it, and without addresses, which may be of a page to read.
func (a *attempt) words(message string) string {
	return a.withoutModel(link.ReplaceAllString(strings.ToLower(message), " "))
}

// namesAField says whether a failure speaks of something that we or the user put
// into the request.
func (a *attempt) namesAField(failure *log.Error) bool {
	for _, f := range optional(a.options.API) {
		if a.says(failure, f.Words...) {
			return true
		}
	}
	return a.says(failure, "image") || a.options.Adaptive && a.says(failure, thinkingWords...) ||
		a.options.Effort != "" && a.says(failure, effortWords...)
}
