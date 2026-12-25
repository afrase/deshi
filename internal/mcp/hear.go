package mcp

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
)

// How long to wait before a stream is opened again. A stream that held for the
// longest of these was a good one, and the wait begins anew. Changed by tests
// only.
var (
	firstPause = time.Second
	maxPause   = time.Minute
)

// hear opens the stream on which the server tells what has changed, and gives
// it as one that never breaks. The SDK would wait for such a server's first
// word before it says that it is connected, and would give up the whole
// connection when the stream has broken a few times, as it does behind
// a proxy.
func (w *web) hear(req *http.Request) *http.Response {
	r, out := io.Pipe()
	go func() {
		defer func() { _ = out.Close() }()
		defer func() { _ = recover() }()
		w.relay(req, out)
	}()
	return &http.Response{
		Status: "200 OK", StatusCode: http.StatusOK, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{"Content-Type": {eventStream}}, Body: r, ContentLength: -1, Request: req,
	}
}

// relay writes to out what the server tells, until nobody listens any more.
func (w *web) relay(req *http.Request, out io.Writer) {
	ctx := req.Context()
	h := &hearer{out: out}
	client := &http.Client{Transport: w.next, CheckRedirect: stay}
	pause := firstPause
	for again := false; ; again = true {
		next, err := anew(req, h.id)
		if err != nil {
			return
		}
		began := time.Now()
		if resp, err := client.Do(next); err == nil {
			if streams(resp) {
				if again {
					w.missed()
				}
				err = h.pass(resp.Body)
			}
			_ = resp.Body.Close()
			if err != nil {
				return
			}
			if hasNone(resp) {
				<-ctx.Done()
				return
			}
		}
		if time.Since(began) > maxPause {
			pause = firstPause
		}
		timer := time.NewTimer(max(pause, h.pause))
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return
		}
		pause = min(2*pause, maxPause)
	}
}

// hasNone says whether the server has no such stream, which is allowed. One
// that says nothing at all may only have been cut off.
func hasNone(resp *http.Response) bool {
	switch kind := mediaType(resp); {
	case resp.StatusCode == http.StatusRequestTimeout, resp.StatusCode == http.StatusTooManyRequests:
		return false
	case resp.StatusCode >= http.StatusBadRequest:
		return resp.StatusCode < http.StatusInternalServerError
	default:
		return kind != "" && kind != eventStream
	}
}

// anew makes the request for one more try. last is the last event that came.
func anew(req *http.Request, last string) (*http.Request, error) {
	next := req.Clone(req.Context())
	if req.GetBody != nil {
		body, err := req.GetBody()
		if err != nil {
			return nil, err
		}
		next.Body = body
	}
	if last != "" && req.Method == http.MethodGet {
		next.Header.Set(eventHeader, last)
	}
	return next, nil
}

// hearer passes on whole messages. The start of one, or something else, would
// end the connection.
type hearer struct {
	out   io.Writer
	id    string        // of the last event
	pause time.Duration // that the server has asked for
}

// lineCost is about what is kept for a line beside its text.
const lineCost = 64

var errUnheard = errors.New("there is nothing more to hear")

// pass returns nil when the stream breaks, and an error when it is over for good.
func (h *hearer) pass(body io.Reader) error {
	r := bufio.NewReader(body)
	var data [][]byte
	size := 0
	for {
		line, err := readLine(r)
		if err != nil {
			return nil //nolint:nilerr // a broken stream is opened again, whatever broke it
		}
		line = bytes.TrimRight(line, "\r\n")
		if len(line) == 0 {
			if err := h.tell(bytes.Join(data, []byte("\n"))); err != nil {
				return err
			}
			data, size = nil, 0
			continue
		}
		field, value, _ := bytes.Cut(line, []byte(":"))
		value = bytes.TrimPrefix(value, []byte(" "))
		switch string(field) {
		case "data":
			// An empty line takes memory too, and there may be no end of them.
			if size += len(line) + lineCost; size > maxMessage {
				return nil
			}
			data = append(data, value)
		case "id":
			h.id = strings.Clone(string(value))
		case "retry":
			if ms, err := strconv.ParseInt(string(value), 10, 32); err == nil && ms > 0 {
				h.pause = time.Duration(ms) * time.Millisecond
			}
		}
	}
}

func (h *hearer) tell(data []byte) error {
	m, err := jsonrpc.DecodeMessage(data)
	if err != nil {
		return nil //nolint:nilerr // not a message, or none at all
	}
	if answer, ok := m.(*jsonrpc.Response); ok {
		// It ends what the stream was asked for. After an error there is no point in
		// asking again, and otherwise the SDK never hears that it was over.
		if answer.Error != nil {
			return errUnheard
		}
		return nil
	}
	line, err := jsonrpc.EncodeMessage(m)
	if err != nil {
		return nil //nolint:nilerr // the same
	}
	if _, err := fmt.Fprintf(h.out, "data: %s\n\n", line); err != nil {
		return errUnheard
	}
	return nil
}
