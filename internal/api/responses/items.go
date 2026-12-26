package responses

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
)

// output is one item of the reply.
type output struct {
	place  int // that the server gave it
	item   item
	raw    json.RawMessage // nil: only pieces have come
	done   bool            // raw is all of it
	pieces strings.Builder // of its text or its arguments, for a server that never sends the whole
}

// items are those of a reply as they come. Not every server counts them, and then all
// have the same place: an item that begins where another one was is a new one. A
// call is known by its id, though, and stays one call however often it comes,
// since each would be run.
type items struct {
	all   []*output
	at    map[int]*output // the one that a place stands for now
	clash bool            // two different calls had one id
}

// begin takes in an item that is announced. More of it is to come.
func (s *items) begin(place int, raw json.RawMessage) {
	i := read(raw)
	o := s.call(i)
	switch now := s.at[place]; {
	case o != nil:
	case now != nil && now.raw == nil:
		o = now
	default:
		o = s.add(place)
	}
	s.at[place] = o
	s.clash = s.clash || differ(o.item.Name, i.Name)
	if !o.done {
		o.item, o.raw = i, raw
	}
}

// end takes in an item that is whole.
func (s *items) end(place int, raw json.RawMessage) {
	i := read(raw)
	o := s.call(i)
	if o != nil && o.done {
		s.clash = s.clash || differ(o.item.Name, i.Name) || differ(o.arguments(), i.arguments())
		if i.arguments() == "" { // it has less than what is there
			s.at[place] = o
			return
		}
	}
	if o == nil {
		if o = s.at[place]; o == nil || o.done || !o.mayBe(i) {
			o = s.add(place)
		}
	}
	s.at[place] = o
	o.item, o.raw, o.done = i, raw, true
}

// piece takes in some of the text of a message or of a call's arguments. Not every
// server says that an item begins.
func (s *items) piece(place int, kind, text string) {
	o := s.at[place]
	switch {
	case o == nil || o.raw != nil && o.item.Type != kind || o.done && kind == "message":
		o = s.add(place)
		s.at[place] = o
	case o.done: // a call that comes again
		return
	}
	if o.raw == nil && kind == "message" {
		o.raw = json.RawMessage(`{"type":"message","role":"assistant","content":[]}`)
		o.item = read(o.raw)
	}
	o.pieces.WriteString(text)
}

func (s *items) add(place int) *output {
	if s.at == nil {
		s.at = map[int]*output{}
	}
	o := &output{place: place}
	s.all = append(s.all, o)
	return o
}

// call gives the call that i is, if it has come before.
func (s *items) call(i item) *output {
	id := cmp.Or(i.CallID, i.ID)
	for _, o := range s.all {
		if id != "" && i.Type == "function_call" && o.item.Type == i.Type && cmp.Or(o.item.CallID, o.item.ID) == id {
			return o
		}
	}
	return nil
}

// differ says whether two values are not the same. One that wasn't sent may be any.
func differ(a, b string) bool { return a != "" && b != "" && a != b }

// arguments gives those of a call, as far as they have come.
func (o *output) arguments() string { return cmp.Or(o.item.arguments(), o.pieces.String()) }

// mayBe says whether i can be the whole of what has begun as o. The ids of the
// items say nothing: some servers give each event another one.
func (o *output) mayBe(i item) bool {
	return o.raw == nil || o.item.Type == i.Type && (o.item.CallID == i.CallID || o.item.CallID == "" || i.CallID == "")
}

// inOrder gives the items as they stand in the reply. They may have come in
// another order.
func (s *items) inOrder() []*output {
	return slices.SortedStableFunc(slices.Values(s.all), func(a, b *output) int { return cmp.Compare(a.place, b.place) })
}

// read gives what is known of an item. One of an unknown form is refused when the
// reply is whole.
func read(raw json.RawMessage) item {
	var i item
	_ = json.Unmarshal(raw, &i)
	return i
}
