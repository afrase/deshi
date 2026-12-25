package deshi

import (
	"net/http"
	"regexp"
	"slices"
	"strconv"

	"github.com/afrase/deshi/internal/api/messages"
	"github.com/afrase/deshi/internal/log"
)

// leastOutput is the shortest longest reply that is tried. Below it the number was
// not what was wrong.
const leastOutput = 1000

var number = regexp.MustCompile(`\d+`)

// shorter lets the next reply be shorter if a failure says that the model can't
// write as much as was asked for. Only Anthropic's API has to be given a number,
// and where nobody knows the right one deshi has to begin with some. Most servers
// name the right one when they refuse it; if not, half is tried. What the user has
// typed stays. If the failure is about the chat and the reply together, the chat is
// what has to become shorter: it says nothing of the model.
func (a *attempt) shorter(c Connection, failure *log.Error) bool {
	if API(a.options.API) != APIMessages || a.begun || c.Limits[a.options.Model].Output > 0 ||
		failure.Status != http.StatusBadRequest || ErrorKind(failure.Kind) != KindRefused || !a.says(failure, "max_tokens") ||
		a.says(failure, "context", "input", "prompt") {
		return false
	}
	asked := messages.MaxTokens(a.options.Window, a.options.Output)
	fits := int64(0)
	for _, word := range number.FindAllString(a.withoutModel(failure.Message), -1) {
		if n, err := strconv.ParseInt(word, 10, 64); err == nil && n < asked {
			fits = max(fits, n)
		}
	}
	if fits < leastOutput {
		fits = asked / 2
	}
	if fits < leastOutput {
		return false
	}
	for _, o := range slices.DeleteFunc([]*log.Options{&a.options, a.before}, func(o *log.Options) bool { return o == nil }) {
		o.Output = fits
	}
	a.found.Output = fits
	return true
}
