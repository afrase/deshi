package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
)

// How many requests of a server are under way at a time, and how long each takes
// up its place at least. A server has little to ask of a client that offers it
// nothing, but the SDK would take as many as come: a goroutine for each, and over
// HTTP a connection for each answer.
const (
	maxAsked = 16
	askPause = 100 * time.Millisecond
)

// sieve lets through to the SDK what that has to see: answers, and a few of the
// server's requests at a time. Notifications are used here or by nobody, since
// the SDK keeps all that have come until it gets to them.
type sieve struct {
	changed  func()             // the server has other tools
	progress func(token string) // a sign of life of the call with that token

	mu    sync.Mutex
	taken int                 // places
	asked map[jsonrpc.ID]bool // the requests that have no answer yet
}

// lets says whether the SDK gets a message.
func (s *sieve) lets(m jsonrpc.Message) bool {
	r, ok := m.(*jsonrpc.Request)
	switch {
	case !ok:
		return true
	case r.IsCall():
		return s.ask(r.ID)
	case r.Method == "notifications/tools/list_changed":
		s.changed()
	case r.Method == "notifications/progress":
		var params struct {
			Token any `json:"progressToken"`
		}
		_ = json.Unmarshal(r.Params, &params) // then it is of no call
		if token, ok := params.Token.(string); ok {
			s.progress(token)
		}
	}
	return false
}

func (s *sieve) ask(id jsonrpc.ID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.taken == maxAsked || s.asked[id] {
		return false
	}
	if s.asked == nil {
		s.asked = map[jsonrpc.ID]bool{}
	}
	s.taken++
	s.asked[id] = true
	return true
}

// answered is called when the answer to a request of the server is on its way, or
// never will be.
func (s *sieve) answered(id jsonrpc.ID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.asked[id] {
		return
	}
	delete(s.asked, id)
	time.AfterFunc(askPause, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.taken--
	})
}

// event is one of a stream.
type event struct {
	raw   []byte // its lines as they came, but for remarks
	place []byte // those of them that say where the stream is
	name  string // "" if it has none
	data  []byte
	id    string // "" if it has none
	pause time.Duration
}

// lineCost is about what is kept for a line beside its text.
const lineCost = 64

// readEvent gives the next event, and with an error what there is of it. One
// without an end is errTooLong.
func readEvent(r *bufio.Reader) (event, error) {
	var e event
	var data [][]byte
	size := 0
	for {
		line, err := readLine(r)
		line = bytes.TrimRight(line, "\r\n")
		// A line that begins with a colon is a remark, as one that keeps the
		// connection alive.
		if len(line) > 0 && line[0] != ':' {
			// An empty field takes memory too, and there may be no end of them.
			if size += len(line) + lineCost; size > maxMessage {
				return event{}, errTooLong
			}
			if value, ok := e.add(line); ok {
				data = append(data, value)
			}
		}
		if len(line) == 0 || err != nil {
			e.data = bytes.Join(data, []byte("\n"))
			return e, err
		}
	}
}

// add takes in a line. It gives the value of one with data.
func (e *event) add(line []byte) (data []byte, ok bool) {
	e.raw = append(append(e.raw, line...), '\n')
	name, value, _ := bytes.Cut(line, []byte(":"))
	value = bytes.TrimPrefix(value, []byte(" "))
	switch string(name) {
	case "data":
		return value, true
	case "event":
		e.name = string(value)
	case "id":
		e.id = string(value)
		e.place = append(append(e.place, line...), '\n')
	case "retry":
		if ms, err := strconv.ParseInt(string(value), 10, 32); err == nil && ms > 0 {
			e.pause = time.Duration(ms) * time.Millisecond
		}
		e.place = append(append(e.place, line...), '\n')
	}
	return nil, false
}

// strained is the body of an answer that is a stream, without what the sieve keeps
// back. Of that only the place in the stream is left, from where it can go on
// after a break.
type strained struct {
	io.Closer

	from  *bufio.Reader
	sieve *sieve
	over  *delivery
	ready []byte
	err   error
}

func (s *strained) Read(p []byte) (int, error) {
	for len(s.ready) == 0 {
		if s.err != nil {
			return 0, s.err
		}
		s.ready = s.next()
	}
	n := copy(p, s.ready)
	s.ready = s.ready[n:]
	return n, nil
}

// next gives what the SDK gets of the next event, which may be nothing.
func (s *strained) next() []byte {
	var e event
	e, s.err = readEvent(s.from)
	switch {
	case errors.Is(s.err, errTooLong):
		s.over.note(func(d *delivery) { d.refused = errTooLong })
		return nil
	case s.err != nil && !errors.Is(s.err, io.EOF): // half an event is none
		return nil
	}
	passes := e.name == "" || e.name == "message"
	if m, err := jsonrpc.DecodeMessage(e.data); err == nil && passes {
		passes = s.sieve.lets(m)
	}
	lines := e.raw
	if !passes {
		lines = e.place
	}
	if len(lines) == 0 {
		return nil
	}
	return append(lines, '\n')
}
