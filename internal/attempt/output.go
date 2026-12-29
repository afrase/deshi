package attempt

import (
	"cmp"
	"net/http"
	"regexp"
	"slices"
	"strconv"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/api/messages"
	"github.com/afrase/deshi/internal/connect"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// Only Anthropic's API has to be told how long a reply may be, and where nobody
// knows the right number deshi has to begin with some. It is a try and no limit of
// the model, so it is not shown as one. A refusal makes it smaller, and a reply that
// was cut there makes it larger again. What the user has typed stays.

// leastOutput is the shortest longest reply that is tried. Below it the number was
// not what was wrong.
const leastOutput = 1000

var number = regexp.MustCompile(`\d+`)

// asks gives how long a reply may be with these options.
func asks(o log.Options) int64 { return messages.MaxTokens(o.Window, cmp.Or(o.Asked, o.Output)) }

// tries says whether the number is deshi's to change.
func (a *State) tries(c connect.Connection) bool {
	return connect.API(a.Options.API) == connect.Messages && c.Limits[a.Options.Model].Output == 0
}

// shorter lets the next reply be shorter if a failure says that the model can't
// write as much as was asked for. Most servers name the right number then, and that
// is known of the model from now on. If not, half is tried.
//
// If the failure is about the chat and the reply together, the reply is first asked for
// as short as if nobody had said how long it can be: whoever named the number may have
// had another window in mind, and taking something out of the chat costs more. After
// that the chat is what has to become shorter.
func (a *State) shorter(c connect.Connection, failure *log.Error) bool {
	if !a.tries(c) || a.begun {
		return false
	}
	asked := asks(a.Options)
	kind := api.Kind(failure.Kind)
	if kind == api.TooBig || kind == api.Refused && a.says(failure, "max_tokens") && a.says(failure, "context", "input", "prompt") {
		first := a.Options
		first.Asked = 0
		for _, before := range []int64{asks(a.logged), asks(first), messages.MaxTokens(a.Options.Window, 0)} {
			if before < asked {
				a.ask(before, 0)
				a.Found.Asked = 0
				return true
			}
		}
		return false
	}
	if kind != api.Refused || failure.Status != http.StatusBadRequest || !a.says(failure, "max_tokens") {
		return false
	}
	named := int64(0)
	for _, word := range number.FindAllString(a.withoutModel(failure.Message), -1) {
		if n, err := strconv.ParseInt(word, 10, 64); err == nil && n < asked && n >= leastOutput {
			named = max(named, n)
		}
	}
	fits := cmp.Or(named, asked/2)
	if fits < leastOutput {
		return false
	}
	a.ask(fits, named)
	return true
}

// Longer lets the next reply be longer after one that was cut at a number that
// nobody but deshi has named. A server that has cut it before that has a limit of
// its own.
func (a *State) Longer(c connect.Connection, r log.Reply) {
	asked := asks(a.Options)
	if !a.tries(c) || r.Stop != log.StopLength || r.By != (log.By{a.Options.API, a.Options.URL, a.Options.Model}) ||
		r.Usage != nil && r.Usage.Output < asked*9/10 {
		return
	}
	more := asked * 2
	if a.Options.Window > 0 { // some servers want both the chat and the reply to fit in it
		more = min(more, a.Options.Window/4)
	}
	if a.Options.Output > 0 {
		more = min(more, a.Options.Output)
	}
	if more > asked {
		a.ask(more, 0)
	}
}

// ask changes the number for the next request. named is what the server has said of
// the model, 0 for nothing.
func (a *State) ask(tokens, named int64) {
	for _, o := range slices.DeleteFunc([]*log.Options{&a.Options, a.before}, func(o *log.Options) bool { return o == nil }) {
		o.Asked, o.Output = tokens, cmp.Or(named, o.Output)
	}
	a.Found.Asked, a.Found.Output = tokens, cmp.Or(named, a.Found.Output)
}

// LastReply gives the last one that came whole. It is an empty one if there is none.
func LastReply(records []log.Record) log.Reply {
	for _, r := range slices.Backward(view.Path(records)) {
		if reply, ok := r.Body.(log.Reply); ok && !reply.Cut {
			return reply
		}
	}
	return log.Reply{}
}
