package deshi

import (
	"regexp"
	"slices"
	"strings"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/api/completions"
	"github.com/afrase/deshi/internal/api/messages"
	"github.com/afrase/deshi/internal/api/responses"
	"github.com/afrase/deshi/internal/connect"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// optional gives the fields that the adapter for an API adds by itself.
func optional(a string) []api.Optional {
	switch API(a) {
	case APIMessages:
		return messages.Optional
	case APIResponses:
		return responses.Optional
	case APIChat:
		return completions.Optional
	default:
		return nil
	}
}

// withoutNamed leaves out the fields of ours that a failure names. They stay
// out, also if something else was wrong too.
func (a *attempt) withoutNamed(failure *log.Error) bool {
	if a.begun {
		return false
	}
	var names []string
	for _, f := range optional(a.options.API) {
		if a.sends(f.Name) && a.says(failure, f.Words...) && (!f.Valued || isUnknown(failure)) {
			names = append(names, f.Name)
		}
	}
	if names == nil {
		return false
	}
	if i := slices.Index(names, api.CacheMark); i >= 0 && slices.Contains(names, api.CacheTTL) {
		names = slices.Delete(names, i, i+1) // it only says where the other is
	}
	a.culprit = ""
	a.found.Without = append(a.found.Without, names...)
	a.options.Without = slices.Concat(a.options.Without, names)
	if a.before != nil {
		a.before.Without = slices.Concat(a.before.Without, names)
	}
	return true
}

// sends says whether the last request may have had a field of ours in it.
func (a *attempt) sends(field string) bool {
	o := a.options
	switch field {
	case api.CacheMark:
		return !o.AutoCache && !slices.Contains(o.Without, field)
	case api.CacheTTL:
		return o.Cache != "" && !slices.ContainsFunc(o.Without, isOfCache)
	default:
		return !slices.Contains(o.Without, field)
	}
}

// unknown is how servers say that they don't know a field, and not that its value is
// wrong.
var unknown = regexp.MustCompile(`unknown|unrecogni[sz]ed|unexpected|unsupported (parameter|field|argument|property)|` +
	`not (supported|permitted|allowed|recogni[sz]ed)|(does not|doesn't) support|extra (input|field|parameter)|additional propert`)

func isUnknown(failure *log.Error) bool {
	switch failure.Code {
	case "unsupported_parameter", "unknown_parameter":
		return true
	default:
		return unknown.MatchString(strings.ToLower(failure.Message))
	}
}

// strangeField is how a server says that a field is one too many, without its name or
// with that of something inside it. "unknown error" is no such word.
var strangeField = regexp.MustCompile(`(unknown|unrecogni[sz]ed|unexpected|unsupported)( \w+)? (field|parameter|argument|property)|` +
	`extra (input|field|parameter)|additional propert`)

// guessNext leaves out one field of ours that a refusal may be about, or all that are
// left if it was no refusal: then each try may take long, and says no more than the one
// before.
//
// If the server takes the request now, the last field was the reason. That is kept like
// a name if the server has spoken of a field. What it says of nothing in particular may
// have been a passing fault.
func (a *attempt) guessNext(ours []string, failure *log.Error) {
	if ErrorKind(failure.Kind) == KindRefused {
		ours = ours[:1]
		if strangeField.MatchString(strings.ToLower(failure.Message)) {
			a.culprit = ours[0]
		}
	}
	a.options.Without = slices.Concat(a.options.Without, ours)
}

// guessable gives the fields of ours that may be what a server doesn't take if
// it doesn't say what. p.Effort says that it has answered a request with all of
// them.
func (a *attempt) guessable(p view.Proof) []string {
	var names []string
	for _, f := range optional(a.options.API) {
		if f.Guess && !p.Effort && a.sends(f.Name) {
			names = append(names, f.Name)
		}
	}
	return names
}

// lowerEffort keeps each explicit refusal. The latest list in an error is
// more specific than the model list, which may describe a different API.
func (a *attempt) lowerEffort(failure *log.Error) string {
	switch failure.Code {
	case "unsupported_parameter", "unknown_parameter":
		a.found.NoEffort = true
		return ""
	}
	effort := a.options.Effort
	a.found.Refused = append(a.found.Refused, effort)
	if named := levelsIn(failure.Message, effort); named != nil {
		a.found.Efforts = named
	} else if isUnknown(failure) && !strings.Contains(strings.ToLower(failure.Message), effort) {
		return "" // an unknown field, not a particular value
	}
	if ErrorKind(failure.Kind) != KindRefused {
		return "" // no extra tries after a broken connection or server failure
	}
	levels := a.found.Efforts
	if levels == nil {
		levels = a.options.Efforts
	}
	if levels == nil {
		levels = a.options.Choices
	}
	return connect.LowerEffort(effort, levels)
}

const quoted = "['\"`]([a-z0-9_-]{1,32})['\"`]"

var (
	levelRun = regexp.MustCompile(quoted + `(?:(?:\s*,\s*(?:and\s+|or\s+)?|\s+(?:and|or)\s+)` + quoted + `)+(\s*:)?`)
	level    = regexp.MustCompile(quoted)
	oneLevel = regexp.MustCompile(`\b(?i:supported values are|supported value is):\s*` + quoted + `\.?\s*$`)
)

// levelsIn gives the efforts that a refusal names: one unbroken list of quoted
// words. If there are two that differ, nobody knows which one it is, and nil is
// no answer. Some servers write out a structure of their own around their words,
// so a word in front of a colon is the name of a field, and so is any that
// speaks of the effort itself.
func levelsIn(message, refused string) []string {
	var found []string
	for _, run := range levelRun.FindAllString(message, -1) {
		var words []string
		for _, m := range level.FindAllStringSubmatch(run, -1) {
			words = append(words, m[1])
		}
		if strings.HasSuffix(run, ":") {
			words = words[:len(words)-1]
		}
		if len(words) < 2 || slices.ContainsFunc(words, func(w string) bool { return strings.Contains(w, "effort") }) {
			continue
		}
		words = slices.DeleteFunc(words, func(w string) bool { return w == refused })
		if found != nil && !slices.Equal(found, words) {
			return nil
		}
		found = words
	}
	// A lone quoted word could be the model or the field. Only take it
	// when the server explicitly identifies it as the supported value.
	if found == nil {
		if m := oneLevel.FindStringSubmatch(message); len(m) == 2 && m[1] != refused {
			return []string{m[1]}
		}
	}
	return found
}
