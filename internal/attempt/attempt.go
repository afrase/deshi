// Package attempt chooses what to try after a model refuses a request.
// It changes only the trial request. The session decides when to record it.
package attempt

import (
	"path"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/connect"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// State is what the next request is made with: the options in the log, or
// less than that while the server refuses something of which nobody said that
// the model takes it.
type State struct {
	Options log.Options
	logged  log.Options  // as the log has them, without what was told already
	Start   log.Options  // those that were tried first
	before  *log.Options // to go back to if a guess was wrong; nil: none was made
	guessed bool         // a guess was wrong, so there are no more of them for this chat
	forget  *log.Shrink  // the model's own thinking is left out too; nil: it isn't
	doubt   bool         // that thinking had to go: the effort had to as well, and may have been all that was wrong
	begun   bool         // the server has begun to answer with these options, so it takes them

	unseen *log.Shrink // pictures that no reply has seen are left out; nil: they aren't
	unsure bool        // that is a guess
	tried  bool        // the guess was wrong

	Found   connect.Found // what the server has named so far
	Culprit string        // the field that was left out last, on a guess that will be worth keeping if the server takes the request now

	RefusedBy []connect.API // the APIs over which the server doesn't take the model
	first     *log.Error    // what it said over the first of them
	nowhere   bool          // there is no other left
	mendable  *refused      // the first that named a field too; nil: none did
}

// refused is a request that the server refused, and its words.
type refused struct {
	state   State
	failure log.Error
}

// New starts with the options in the log.
func New(o log.Options) State {
	o = Untold(o)
	return State{Options: o, logged: o, Start: o}
}

// Untold is without what was news when the options were written.
func Untold(o log.Options) log.Options {
	o.Refused, o.Named, o.Moved = "", nil, ""
	return o
}

// leaveOut is simpler for a refusal, of a request with so many tokens. If that
// is more than the window, the size was the reason, whatever the server said,
// unless it names a field or new pictures: the tokens are only estimated. The
// failure gets the kind for the size then.
func (a *State) leaveOut(records []log.Record, half *log.Shrink, failure *log.Error, bytes, tokens int64) bool {
	if api.Kind(failure.Kind) != api.Refused {
		return false
	}
	if a.withoutNamed(failure) {
		return true
	}
	if a.Options.Window > 0 && tokens > a.Options.Window {
		thinking, effort := a.named(a.proven(records, half), failure)
		image := a.says(failure, "image") && len(a.pictures(records, half)) > 0
		if !thinking && !effort && !image {
			failure.Kind = string(api.TooBig)
			return false
		}
	}
	return a.simpler(records, half, failure, bytes)
}

// less lowers the effort or leaves one more field out, or says no if there is none
// that the failure can be about. Only a field that the server has not been proven
// to take is ever left out, and one that it has listed only if it names it: the
// effort, since a list may be right for another API. That goes for the model's
// own thinking in the chat too, which may be there when the field for it is gone.
//
// A field that the failure names stays out. Any other is a guess: if the
// server refuses the request without it too, it comes back. bytes is the size
// of what was refused.
func (a *State) less(p view.Proof, failure *log.Error, bytes int64) bool {
	thinking, effort := a.unproven(p)
	namesThinking, namesEffort := a.named(p, failure)
	named := namesThinking || namesEffort
	effort = effort || namesEffort
	ours := a.guessable(p)
	switch {
	case a.begun:
		return false
	case !thinking && !effort && ours == nil:
		a.goBack()
		return false
	case !named && a.guessed:
		return false
	case !named && a.before == nil:
		before := a.Options
		a.before = &before
	default:
	}
	from := []*log.Options{&a.Options}
	if named && a.before != nil {
		from = append(from, a.before)
	}
	if !named && ours != nil {
		a.guessNext(ours, failure)
		return true
	}
	// If both are named, or none is, the effort is the last to go: the user
	// picked it.
	if namesThinking || thinking && !namesEffort {
		for _, o := range from {
			o.Adaptive, o.Unsure = false, false
		}
		if p.Carries { // it can't go back to a server that knows no thinking
			a.forget = &log.Shrink{Why: Why(failure), Before: bytes}
			a.tried = false // the pictures may have been wrong beside it
		}
		return true
	}
	// A server that speaks of thinking when none is asked for may have meant
	// the effort all along.
	a.doubt = !a.Options.Adaptive && (a.before != nil && a.before.Adaptive || a.says(failure, thinkingWords...))
	var next string
	if namesEffort {
		next = a.lowerEffort(failure)
	}
	for _, o := range from {
		o.Refused, o.Effort, o.Named = a.Start.Effort, next, a.Found.Efforts
	}
	return true
}

// unproven says which of the two may be left out.
func (a *State) unproven(p view.Proof) (thinking, effort bool) {
	switch {
	case a.begun:
		return false, false
	case a.Options.Adaptive:
		thinking = a.Options.Unsure && !p.Thinking
	default: // a rewind may have brought it back
		thinking = p.Carries && a.forget == nil && !p.Thinking
	}
	return thinking, a.Options.Effort != "" && a.Options.Efforts == nil && !p.Effort
}

// The words by which a failure speaks of the model's thinking or of the effort.
var (
	thinkingWords = []string{"thinking", "adaptive", "'reasoning' item", "reasoning item", "type 'reasoning'"}
	effortWords   = []string{"effort", "output_config", "'reasoning'"}
)

// named says which of those a failure speaks of.
func (a *State) named(p view.Proof, failure *log.Error) (thinking, effort bool) {
	thinking, _ = a.unproven(p)
	effort = !a.begun && a.Options.Effort != "" && !p.Effort
	return thinking && a.says(failure, thinkingWords...), effort && a.saysEffort(failure)
}

// saysEffort is whether a failure speaks of the effort. Some servers call it the
// value for reasoning or thinking, and quote it.
func (a *State) saysEffort(failure *log.Error) bool {
	said := strings.ToLower(failure.Message)
	quotes := slices.ContainsFunc([]string{"'", `"`, "`"}, func(q string) bool {
		return strings.Contains(said, q+strings.ToLower(a.Options.Effort)+q)
	})
	return a.Options.Effort != "" && (a.says(failure, effortWords...) || quotes && a.says(failure, "reason", "think"))
}

// proven is view.Proven for the chat as it was sent. half is what was taken out
// of it, or nil. A halved chat has no thinking left in it.
func (a *State) proven(records []log.Record, half *log.Shrink) view.Proof {
	records = view.With(records, a.moved()...)
	if half != nil {
		records = view.With(records, *half)
	}
	return view.Proven(records)
}

// goBack takes back a guess. The request without the fields was refused as
// well, so they were not the reason.
func (a *State) goBack() {
	if a.before == nil {
		return
	}
	a.Options, a.before, a.guessed, a.doubt, a.begun = *a.before, nil, true, false, false
	if a.Options.Adaptive { // else only a halving is left, and that has no thinking either
		a.forget = nil
	}
}

// Changed says whether something is left out that the log still has.
func (a *State) Changed() bool { return !reflect.DeepEqual(a.Options, a.logged) }

// Shown gives the options, now that the server took them, as far as they say
// something of the model. A request with thinking and without the effort may
// never have been sent.
func (a *State) Shown() log.Options {
	o := a.Options
	if a.doubt {
		o.Adaptive = a.Start.Adaptive
	}
	return o
}

// thinkingLevel is what a gateway to another API may call the effort.
var thinkingLevel = regexp.MustCompile(`thinking[ _-]?level`)

// says is whether a failure speaks of one of these. The model's name may have
// such a word in it, with or without what stands before its last slash.
func (a *State) says(failure *log.Error, words ...string) bool {
	said := a.withoutModel(strings.ToLower(failure.Param + " " + failure.Message))
	if a.Options.Effort != "" { // else a level can only come from the field for thinking
		said = thinkingLevel.ReplaceAllString(said, "effort")
	}
	return slices.ContainsFunc(words, func(word string) bool { return strings.Contains(said, word) })
}

func (a *State) withoutModel(words string) string {
	model := strings.ToLower(a.Options.Model)
	return strings.NewReplacer(model, " ", path.Base(model), " ").Replace(words)
}

// lostReasoning is how a server says that it can't use reasoning which it has
// given: it was made with another key, or it was to be looked up by its id.
var lostReasoning = regexp.MustCompile(`item with id .* not found|encrypted[ _]content.*(decrypt|verif|pars)`)

// withoutReasoning leaves out the model's own reasoning so far if the server says
// that it can't use it, and nothing else.
func (a *State) withoutReasoning(records []log.Record, half *log.Shrink, failure *log.Error, bytes int64) bool {
	switch {
	case a.begun || a.forget != nil || !a.proven(records, half).Carries:
		return false
	case failure.Code != "invalid_encrypted_content" && !lostReasoning.MatchString(strings.ToLower(failure.Message)):
		return false
	}
	a.forget = &log.Shrink{Why: Why(failure), Before: bytes}
	return true
}

// Halve is view.Halve for the chat as it was refused. The size and something
// else may both be wrong, so what was no help before the halving is tried once
// more.
//
// If the failure speaks of images, half of them would be refused again: the
// chat may have moved to a model that knows none. A server that has begun to
// answer takes them, though.
func (a *State) Halve(records []log.Record, failure *log.Error) ([]log.Drop, bool) {
	a.guessed, a.tried = false, false
	noImages := !a.begun && api.Kind(failure.Kind) == api.Refused && a.says(failure, "image")
	return view.Halve(view.With(records, a.LeftOut(nil)...), noImages)
}

// Compacted is for a chat that was made shorter in between: of what was left
// out only what a server has named still is.
func (a *State) Compacted() {
	a.goBack()
	a.guessed, a.forget = false, nil
	a.unseen, a.unsure, a.tried = nil, false, false
}

// mayBeAField says whether a failure that no more tries will mend may be about
// a field. Some gateways answer so, although it is the request that is wrong. A
// server that says when to come back means itself, and is not asked before that.
func mayBeAField(failure *log.Error) bool {
	if time.Duration(failure.RetryAfter)*time.Millisecond > api.MaxWait {
		return false
	}
	switch api.Kind(failure.Kind) {
	case api.ServerError, api.Broken, api.NotFound:
		return true
	default:
		return false
	}
}

// Answered takes in what came of a reply before it was lost. If any did, the
// server took the request as it was, and no field of it is the reason that the
// rest is missing.
func (a *State) Answered(r log.Reply) { a.begun = a.begun || r.Text != "" || r.Thinking != "" }

// Accepted rules out a return to the options from before a guess.
func (a *State) Accepted() { a.before, a.unsure = nil, false }
