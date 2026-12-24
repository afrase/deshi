package deshi

import (
	"time"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

// history gives the events of the chat as it stands, without what was
// rewound.
func history(records []log.Record) []Event {
	return eventsOf(view.History(records))
}

func eventsOf(records []log.Record) []Event {
	var events []Event
	for _, r := range records {
		if e, ok := eventOf(r); ok {
			events = append(events, e)
		}
	}
	return events
}

// eventOf gives a record's event. It uses nothing but the record, so an
// event is the same live and on replay. A record of an unknown kind has
// none.
func eventOf(r log.Record) (Event, bool) {
	body := bodyOf(r.Body)
	return Event{N: r.N, Time: r.Time, Body: body}, body != nil
}

func bodyOf(body log.Body) Body {
	switch b := body.(type) {
	case log.Session:
		return started(b)
	case log.Options:
		return OptionsChanged{Connection: b.Connection, Model: b.Model, Effort: b.Effort, Limits: Limits{Window: b.Window, Output: b.Output}}
	case log.Turn:
		return TurnStarted(b)
	case log.Input:
		return input(b)
	case log.Request:
		return RequestStarted(b)
	case log.Void:
		return RequestVoid{Request: b.Request, Error: *errorOf(&b.Error), Usage: (*Usage)(b.Usage), Again: b.Again}
	case log.Reply:
		return reply(b)
	case log.Command:
		return CommandStarted{Call: b.Call, Command: b.Command, PID: b.PID, Started: b.Start, Output: b.Out}
	case log.Result:
		return CommandResult{Call: b.Call, How: b.How, Exit: b.Exit, Took: ms(b.Took), Text: b.Text, Left: b.Left}
	case log.Ended:
		return CommandEnded{Call: b.Call, How: b.How, Exit: b.Exit, Took: ms(b.Took)}
	case log.Shrink:
		return shrunk(b)
	case log.Compact:
		return Compacted{
			Request: b.Request, By: b.By, How: b.How, Text: b.Text,
			Before: b.Before, After: b.After, Usage: (*Usage)(b.Usage),
		}
	case log.Rewind:
		return Rewound(b)
	case log.End:
		return TurnEnded{Turn: b.Turn, How: b.How, Error: errorOf(b.Error)}
	default:
		return nil
	}
}

func started(s log.Session) Started {
	e := Started{ID: s.ID, Folder: s.Folder}
	if s.From != nil {
		e.From, e.At = s.From.ID, s.From.At
	}
	return e
}

func input(in log.Input) Input {
	e := Input{ID: in.ID, Text: in.Text, Notes: in.Notes, Steered: in.Steered}
	for _, i := range in.Images {
		e.Images = append(e.Images, InputImage{Type: i.Type, File: i.File})
	}
	return e
}

func reply(r log.Reply) Reply {
	e := Reply{
		Request: r.Request, Text: r.Text, Thinking: r.Thinking,
		Stop: r.Stop, Cut: r.Cut, Usage: (*Usage)(r.Usage),
	}
	for _, c := range r.Calls {
		e.Calls = append(e.Calls, Call{Call: c.Call, Command: c.Command})
	}
	return e
}

func shrunk(s log.Shrink) Shrunk {
	e := Shrunk{Why: s.Why, Before: s.Before, After: s.After}
	for _, d := range s.Drop {
		if d.Image != nil {
			e.Images++
		} else {
			e.Outputs++
		}
	}
	return e
}

func errorOf(e *log.Error) *Error {
	if e == nil {
		return nil
	}
	return &Error{
		Kind: ErrorKind(e.Kind), Status: e.Status, Code: e.Code, Message: e.Message,
		RequestID: e.RequestID, RetryAfter: ms(e.RetryAfter),
	}
}

func ms(n int64) time.Duration { return time.Duration(n) * time.Millisecond }
