package attempt

import (
	"strconv"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/connect"
	"github.com/afrase/deshi/internal/log"
)

// Request describes what was sent. Half is the trial shrink, if any.
type Request struct {
	Conn          connect.Connection
	Records       []log.Record
	Half          *log.Shrink
	Bytes, Tokens int64
}

// Before gives the size to record if this request has to be shortened.
// Pictures left out on a guess may come back.
func (a *State) Before(size int64) int64 {
	if a.unsure {
		return a.unseen.Before
	}
	return size
}

// Retry tries a different API or a smaller request. If neither is possible,
// it returns the refusal that may call for halving the chat, or nil if
// changing the size cannot help. A refusal may turn out to be about size
// even if the server didn't say so.
func (a *State) Retry(h Models, r Request, failure *log.Error) (retry bool, refused *log.Error) {
	if a.withoutReasoning(r.Records, r.Half, failure, r.Bytes) || a.move(h, r.Conn, failure) {
		return true, nil
	}
	failure = a.toMend(failure)
	if failure == nil {
		return false, nil
	}
	if a.shorter(r.Conn, failure) || a.leaveOut(r.Records, r.Half, failure, r.Bytes, r.Tokens) {
		return true, nil
	}
	if api.Kind(failure.Kind) == api.TooBig || api.Kind(failure.Kind) == api.Refused {
		return false, failure
	}
	return false, nil
}

// AfterRetries gives a gateway that kept failing one last try without
// unproven fields or pictures.
func (a *State) AfterRetries(records []log.Record, half *log.Shrink, failure *log.Error, size int64) bool {
	return !a.nowhere && mayBeAField(failure) && a.simpler(records, half, failure, size)
}

// Why gives the reason of a shrink in the server's shortest words.
func Why(failure *log.Error) string {
	if failure.Status != 0 {
		return strconv.Itoa(failure.Status)
	}
	return failure.Kind
}
