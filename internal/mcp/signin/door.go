package signin

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"sync"
	"time"
)

const callbackPath = "/callback"

// door is where the browser comes back to, for one sign-in. It is on this
// machine only.
type door struct {
	state string // whoever comes has to have it
	port  int
	web   *http.Server
	came  chan answer // takes one
	first sync.Once
}

// answer is what the authorization server says through the browser.
type answer struct{ code, issuer, problem, description string }

// newDoor opens one on a port, or for 0 on any that is free.
func newDoor(ctx context.Context, port int) (*door, error) {
	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, fmt.Errorf("the browser can't come back to the port %d: %w", port, err)
	}
	where, ok := l.Addr().(*net.TCPAddr)
	if !ok {
		return nil, errors.Join(errors.New("the browser can't come back"), l.Close())
	}
	d := &door{state: rand.Text(), port: where.Port, came: make(chan answer, 1)}
	d.web = &http.Server{
		Handler: d, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, MaxHeaderBytes: 64 << 10,
		ErrorLog: log.New(io.Discard, "", 0), // else it writes to the program's
	}
	d.web.SetKeepAlivesEnabled(false)
	go func() {
		defer func() { _ = recover() }()
		_ = d.web.Serve(l) // until close
	}()
	return d, nil
}

// address is what the authorization server is told. The protocol wants localhost,
// and that is what people register by hand for other agents.
func (d *door) address() string { return fmt.Sprintf("http://localhost:%d%s", d.port, callbackPath) }

// close returns when nobody can come in any more. The page that is being sent has
// a moment to arrive.
func (d *door) close() {
	soon, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if d.web.Shutdown(soon) != nil {
		_ = d.web.Close()
	}
}

const (
	pageDone  = "That is all in the browser. The program that asked you to sign in says whether it worked. You can close this page."
	pageWrong = "Nobody waits for this sign-in. Start it again in the program that asked you to sign in."
)

// ServeHTTP takes the first one who has the state. Any page in the browser can
// send somebody here, so others change nothing.
func (d *door) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != callbackPath || r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	taken := false
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(d.state)) == 1 {
		d.first.Do(func() {
			taken = true
			defer func() {
				d.came <- answer{code: q.Get("code"), issuer: q.Get("iss"), problem: q.Get("error"), description: q.Get("error_description")}
			}()
			d.page(w, http.StatusOK, pageDone)
		})
	}
	if !taken {
		d.page(w, http.StatusBadRequest, pageWrong)
	}
}

// page shows a text. The address it is at has a code in it, so it leads nowhere
// and is kept by nobody.
func (*door) page(w http.ResponseWriter, status int, text string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, "<!doctype html><html lang=\"en\"><title>deshi</title><p>"+text+"</p></html>\n") // the browser may be gone
}

// wait sends the user to an address and gives what comes back.
func (d *door) wait(ctx context.Context, address string, open func(string) error) (answer, error) {
	late := fmt.Errorf("nobody signed in within %.0f minutes", limit.Minutes())
	ctx, cancel := context.WithTimeoutCause(ctx, limit, late)
	defer cancel()
	opened := make(chan error, 1)
	go func() { // it may take as long as the browser is open
		err := errors.New("a fault in the program")
		defer func() {
			_ = recover()
			opened <- err
		}()
		err = open(address)
	}()
	for {
		select {
		case a := <-d.came:
			return a, nil
		case err := <-opened:
			if err != nil {
				select {
				case a := <-d.came: // so it did open
					return a, nil
				default:
				}
				return answer{}, fmt.Errorf("the browser was not opened: %w", err)
			}
			opened = nil
		case <-ctx.Done():
			return answer{}, context.Cause(ctx)
		}
	}
}
