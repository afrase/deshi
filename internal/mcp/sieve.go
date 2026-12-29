package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"strconv"
	"sync"
	"time"
)

// Bound both the number of outstanding answers to servers and their rate.
const (
	maxAsked = 16
	askPause = 100 * time.Millisecond
)

// sieve handles unsolicited messages on the reader, without an unbounded
// queue. Only a request that needs a reply gets a goroutine.
type sieve struct {
	life     context.Context    //nolint:containedctx // replies end with the client, not with the interrupted request
	changed  func()             // the server has other tools
	progress func(token string) // a sign of life of the call with that token

	mu    sync.Mutex
	taken int             // places
	asked map[string]bool // the requests that have no answer yet
}

func (s *sieve) handle(m message, to server) {
	switch {
	case m.call():
		if s.ask(string(m.ID)) {
			go s.answer(m, to)
		}
	case m.Method == "notifications/tools/list_changed":
		s.changed()
	case m.Method == "notifications/progress":
		var p struct {
			Token string `json:"progressToken"`
		}
		if json.Unmarshal(m.Params, &p) == nil && p.Token != "" {
			s.progress(p.Token)
		}
	}
}

//nolint:contextcheck // replies belong to the connection, not to a request it interrupted
func (s *sieve) answer(m message, to server) {
	defer func() { _ = recover() }()
	defer s.answered(string(m.ID))
	ctx, cancel := context.WithTimeout(s.life, replyLimit)
	defer cancel()
	response := message{RPC: "2.0", ID: m.ID, version: m.version}
	if m.Method == "ping" {
		response.Result = json.RawMessage("{}")
	} else {
		response.Error = &rpcError{Code: methodNotFound, Message: "method not found"}
	}
	_, _ = to.send(ctx, response)
}

func (s *sieve) ask(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.taken == maxAsked || s.asked[id] {
		return false
	}
	if s.asked == nil {
		s.asked = map[string]bool{}
	}
	s.taken++
	s.asked[id] = true
	return true
}

// answered is called when the answer to a request of the server is on its way, or
// never will be.
func (s *sieve) answered(id string) {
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
	name  string // "" if it has none
	data  []byte
	id    *string // nil leaves the position alone; "" clears it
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
	name, value, _ := bytes.Cut(line, []byte(":"))
	value = bytes.TrimPrefix(value, []byte(" "))
	switch string(name) {
	case "data":
		return value, true
	case "event":
		e.name = string(value)
	case "id":
		if !bytes.ContainsRune(value, 0) {
			e.id = new(string(value))
		}
	case "retry":
		if ms, err := strconv.ParseInt(string(value), 10, 32); err == nil && ms > 0 {
			e.pause = time.Duration(ms) * time.Millisecond
		}
	}
	return nil, false
}
