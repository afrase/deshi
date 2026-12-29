package mcp

import (
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"sync/atomic"
)

// wire is the innermost part. It notes how far a request got, whatever the
// caller's part around it does with it.
type wire struct{ base http.RoundTripper }

func (w wire) RoundTrip(req *http.Request) (*http.Response, error) {
	d := deliveryOf(req.Context())
	if d == nil || req.Method != http.MethodPost {
		return w.base.RoundTrip(req)
	}
	// On a reused HTTP/1 connection Go can rewind a non-idempotent
	// POST when it wrote zero bytes. An idempotency header or HTTP/2
	// would let it retry even after sending the body. Don't allow that.
	var rewind atomic.Bool
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			d.handedOver()
			conn, secure := info.Conn.(*tls.Conn)
			rewind.Store(info.Reused && (!secure || conn.ConnectionState().NegotiatedProtocol != "h2"))
		},
	}))
	_, key := req.Header["Idempotency-Key"]
	_, other := req.Header["X-Idempotency-Key"]
	if key || other {
		req.GetBody = nil
	} else if body := req.GetBody; body != nil {
		// Even HTTP/2 can replace a connection that died before it
		// started reading. Watch every copy, including the replacement.
		var read atomic.Bool
		req.Body = watchedBody{req.Body, &read}
		req.GetBody = func() (io.ReadCloser, error) {
			if !rewind.Load() && read.Load() {
				return nil, errors.New("the request can't safely be sent again")
			}
			next, err := body()
			if err != nil {
				return nil, err
			}
			return watchedBody{next, &read}, nil
		}
	}
	resp, err := w.base.RoundTrip(req)
	d.note(func(d *delivery) {
		d.err, d.status, d.challenge, d.body = err, 0, nil, ""
		if resp != nil {
			d.status, d.challenge = resp.StatusCode, resp.Header.Values("WWW-Authenticate")
		}
	})
	return resp, err
}

type watchedBody struct {
	io.ReadCloser
	read *atomic.Bool
}

func (b watchedBody) Read(p []byte) (int, error) {
	b.read.Store(true)
	return b.ReadCloser.Read(p)
}
