package engine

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
		return OptionsChanged{
			Connection: b.Connection, Model: b.Model, Effort: b.Effort, Refused: b.Refused, Named: b.Named,
			API: API(b.API), Moved: b.Moved,
			Limits: Limits{Window: b.Window, Output: b.Output},
		}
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
		return CommandStarted{
			Call: b.Call, Command: b.Command, Server: b.Server, Tool: b.Tool, PID: b.PID, Started: b.Start, Output: b.Out,
		}
	case log.Result:
		return CommandResult{
			Call: b.Call, How: b.How, Exit: b.Exit, Took: ms(b.Took), Text: b.Text, Left: b.Left,
			Failed: b.Failed, Images: images(b.Images), Output: b.Out,
			Written: written(b), Reason: reason(b), Files: b.Named,
		}
	case log.Ended:
		return CommandEnded{Call: b.Call, How: b.How, Exit: b.Exit, Took: ms(b.Took), Left: b.Left, Reason: b.Reason}
	case log.Shrink:
		return shrunk(b)
	case log.Compact:
		return Compacted{
			Request: b.Request, By: b.By, How: b.How, Text: b.Text,
			Before: b.Before, After: b.After, Usage: (*Usage)(b.Usage), Summary: summaryOf(b),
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
	return Input{ID: in.ID, Text: in.Text, Notes: in.Notes, Steered: in.Steered, Images: images(in.Images), Skill: (*InputSkill)(in.Skill)}
}

func images(logged []log.Image) []InputImage {
	var all []InputImage
	for _, i := range logged {
		all = append(all, InputImage{Type: i.Type, File: i.File})
	}
	return all
}

func reply(r log.Reply) Reply {
	e := Reply{
		Request: r.Request, Text: r.Text, Thinking: r.Thinking,
		Stop: r.Stop, Cut: r.Cut, Usage: (*Usage)(r.Usage),
	}
	for _, c := range r.Calls {
		e.Calls = append(e.Calls, Call{Call: c.Call, Command: c.Command, Description: c.Description, Tool: c.Tool, Input: c.Input})
	}
	return e
}

func shrunk(s log.Shrink) Shrunk {
	e := Shrunk{New: s.New, Why: s.Why, Before: s.Before, After: s.After}
	for _, d := range s.Drop {
		if d.Image != nil {
			e.Images++
		} else {
			e.Outputs++
		}
	}
	return e
}

func ms(n int64) time.Duration { return time.Duration(n) * time.Millisecond }
