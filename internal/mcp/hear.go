package mcp

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"net/http"
	"time"
)

// How long to wait before a stream is opened again. Changed by tests only.
var (
	firstPause = time.Second
	maxPause   = time.Minute
)

// watch maintains the separate notification stream. An old server may
// wait until the first change to send even the HTTP headers. Neither that
// nor a disconnected stream may block a call.
func (w *web) watch(ctx context.Context, m message) {
	method := http.MethodGet
	if m.call() {
		method = http.MethodPost
	}
	var h hearer
	pause := firstPause
	for again := false; ctx.Err() == nil; again = true {
		began := time.Now()
		if resp, err := w.open(ctx, method, m, h.id); err == nil {
			if streams(resp) {
				if again {
					w.missed()
				}
				answer, _ := h.read(resp.Body, w, m)
				_ = resp.Body.Close()
				if answer.Error != nil {
					return
				}
			} else {
				_ = resp.Body.Close()
				if hasNone(resp) {
					return
				}
			}
		}
		if time.Since(began) > maxPause {
			pause = firstPause
		}
		if !waitFor(ctx, max(pause, h.pause)) {
			return
		}
		pause = min(2*pause, maxPause)
	}
}

// hasNone says whether the server has no such stream, which is allowed.
func hasNone(resp *http.Response) bool {
	if resp.StatusCode >= http.StatusBadRequest {
		return !temporary(resp.StatusCode)
	}
	kind := mediaType(resp)
	return kind != "" && kind != eventStream
}

func temporary(status int) bool {
	return status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= http.StatusInternalServerError
}

func waitFor(ctx context.Context, pause time.Duration) bool {
	timer := time.NewTimer(pause)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// stream owns the response body. Only a GET with the server's event id
// may resume a broken answer. The original POST never goes out again.
func (w *web) stream(ctx context.Context, body io.ReadCloser, m message) (message, error) {
	const retries = 5
	// A refused GET says nothing about delivery of the POST.
	ctx = context.WithValue(ctx, deliveryKey{}, (*delivery)(nil))
	var h hearer
	pause := firstPause
	tries := 0
	for {
		before := h.id
		answer, err := h.read(body, w, m)
		if err == nil {
			// An answer can precede the end of the body. Leave the connection
			// reusable without making the caller wait for the end.
			go drain(body)
			return answer, nil
		}
		_ = body.Close()
		if h.id == "" || errors.Is(err, errTooLong) || ctx.Err() != nil {
			return message{}, err
		}
		// A long call may span many streams. Count only attempts that
		// have not advanced the position, including failed GETs.
		if h.id != before {
			tries, pause = 0, firstPause
		}
		for tries < retries {
			if !waitFor(ctx, max(pause, h.pause)) {
				return message{}, ctx.Err()
			}
			tries++
			pause = min(2*pause, maxPause)
			var retry bool
			body, retry, err = w.resume(ctx, m.version, h.id)
			if !retry {
				break
			}
		}
		if err != nil {
			return message{}, err
		}
	}
}

// resume opens only a GET. A temporary failure can be retried at the
// same position, but an explicit refusal or a changed session cannot.
func (w *web) resume(ctx context.Context, version, id string) (body io.ReadCloser, retry bool, err error) {
	m := message{version: version}
	resp, err := w.open(ctx, http.MethodGet, m, id)
	if err != nil {
		_, refused := errors.AsType[*UndoneError](err)
		return nil, !refused && ctx.Err() == nil, err
	}
	if err := w.sessionFrom(resp, m); err != nil {
		_ = resp.Body.Close()
		return nil, false, err
	}
	if !streams(resp) {
		_ = resp.Body.Close()
		return nil, temporary(resp.StatusCode), errors.New("the server could not resume the answer")
	}
	return resp.Body, false, nil
}

func drain(body io.ReadCloser) {
	defer func() { _ = recover() }()
	defer func() { _ = body.Close() }()
	_, _ = io.CopyN(io.Discard, body, 4<<10)
}

// A hearer remembers the position across interruptions of a single stream.
type hearer struct {
	id    string
	pause time.Duration
}

func (h *hearer) read(body io.Reader, w *web, request message) (message, error) {
	r := bufio.NewReader(body)
	for {
		e, err := readEvent(r)
		if err != nil && !errors.Is(err, io.EOF) {
			return message{}, err
		}
		// Never resume past an event that ended halfway through.
		if err == nil && e.id != nil {
			h.id = *e.id
		}
		h.pause = cmp.Or(e.pause, h.pause)
		if e.name == "" || e.name == "message" {
			if m, ok := parseMessage(e.data); ok {
				if m.Method != "" {
					m.version = request.version
					w.sieve.handle(m, w)
				} else if bytes.Equal(m.ID, request.ID) {
					return m, nil
				}
			}
		}
		if err != nil {
			return message{}, io.ErrUnexpectedEOF
		}
	}
}
