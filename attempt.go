package deshi

import (
	"cmp"
	"path"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// attempt is what the next request is made with: the options in the log, or
// less than that while the server refuses something of which nobody said that
// the model takes it.
type attempt struct {
	options log.Options
	logged  log.Options  // as the log has them, without Refused
	before  *log.Options // to go back to if a guess was wrong; nil: none was made
	guessed bool         // a guess was wrong, so there are no more of them
	forget  *log.Shrink  // the model's own thinking is left out too; nil: it isn't
	begun   bool         // the server has begun to answer with these options, so it takes them
}

func newAttempt(o log.Options) attempt {
	o.Refused = ""
	return attempt{options: o, logged: o}
}

// less leaves one more field out after a failure, or says no if there is none
// that the failure can be about. Only a field that the server never listed and
// has not been proven to take is ever left out. That goes for the model's own
// thinking in the chat too, which may be there when the field for it is gone.
//
// A field that the failure names stays out. Any other is a guess: if the
// server refuses the request without it too, it comes back. bytes is the size
// of what was refused.
func (a *attempt) less(p view.Proof, failure *log.Error, bytes int64) bool {
	thinking := !p.Thinking && a.options.Adaptive && a.options.Unsure
	if !a.options.Adaptive { // a rewind may have brought it back
		thinking = !p.Thinking && p.Carries && a.forget == nil
	}
	effort := a.options.Effort != "" && a.options.Efforts == nil && !p.Effort
	namesThinking := thinking && names(failure, a.options.Model, "thinking", "adaptive")
	namesEffort := effort && names(failure, a.options.Model, "effort", "output_config")
	named := namesThinking || namesEffort
	switch {
	case a.begun:
		return false
	case !thinking && !effort:
		a.goBack()
		return false
	case !named && a.guessed:
		return false
	case !named && a.before == nil:
		before := a.options
		a.before = &before
	default:
	}
	from := []*log.Options{&a.options}
	if named && a.before != nil {
		from = append(from, a.before)
	}
	// If both are named, or none is, the effort is the last to go: the user
	// picked it.
	if namesThinking || thinking && !namesEffort {
		for _, o := range from {
			o.Adaptive, o.Unsure = false, false
		}
		if p.Carries { // it can't go back to a server that knows no thinking
			a.forget = &log.Shrink{Why: why(failure), Before: bytes}
		}
		return true
	}
	for _, o := range from {
		o.Refused, o.Effort = o.Effort, ""
	}
	return true
}

// goBack takes back a guess. The request without the fields was refused as
// well, so they were not the reason.
func (a *attempt) goBack() {
	if a.before == nil {
		return
	}
	a.options, a.before, a.guessed, a.begun = *a.before, nil, true, false
	if a.options.Adaptive { // else only a halving is left, and that has no thinking either
		a.forget = nil
	}
}

// changed says whether something is left out that the log still has.
func (a *attempt) changed() bool { return !reflect.DeepEqual(a.options, a.logged) }

// names says whether a failure speaks of one of these. The model's name may
// have such a word in it, with or without what stands before its last slash.
func names(failure *log.Error, model string, words ...string) bool {
	model = strings.ToLower(model)
	said := strings.NewReplacer(model, " ", path.Base(model), " ").Replace(strings.ToLower(failure.Message))
	return slices.ContainsFunc(words, func(word string) bool { return strings.Contains(said, word) })
}

// shrink gives what is left out of the chat itself: half of it, the thinking,
// or nil. Half of it is without the thinking too.
func (a *attempt) shrink(half *log.Shrink) *log.Shrink { return cmp.Or(half, a.forget) }

// halve is view.Halve for the chat as it was refused.
func (a *attempt) halve(records []log.Record) ([]log.Drop, bool) {
	if a.forget != nil {
		records = with(records, *a.forget)
	}
	return view.Halve(records)
}

// mayBeAField says whether a failure that no more tries will mend may be about
// a field. Some gateways answer so, although it is the request that is wrong. A
// server that says when to come back means itself, and is not asked before that.
func mayBeAField(failure *log.Error) bool {
	if time.Duration(failure.RetryAfter)*time.Millisecond > api.MaxWait {
		return false
	}
	switch ErrorKind(failure.Kind) {
	case KindServerError, KindBroken, KindNotFound:
		return true
	default:
		return false
	}
}

// answered takes in what came of a reply before it was lost. If any did, the
// server took the request as it was, and no field of it is the reason that the
// rest is missing.
func (a *attempt) answered(r log.Reply) { a.begun = a.begun || r.Text != "" || r.Thinking != "" }
