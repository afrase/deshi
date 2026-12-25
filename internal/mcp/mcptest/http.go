package mcptest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
)

// Server is a tool server behind an HTTP address.
type Server struct {
	core    *core
	journal *Journal

	mu       sync.Mutex
	sessions map[string]bool
	made     int
	broken   chan struct{} // closed when the streams that tell of changes break
}

// NewServer makes one that writes to a journal.
func NewServer(script Script, journal *Journal) *Server {
	return &Server{core: newCore(script, journal.write), journal: journal, sessions: map[string]bool{}, broken: make(chan struct{})}
}

// Forget ends all sessions, as a server does that was started anew.
func (s *Server) Forget() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.sessions)
}

// Break ends all streams that tell of changes.
func (s *Server) Break() {
	s.mu.Lock()
	defer s.mu.Unlock()
	close(s.broken)
	s.broken = make(chan struct{})
}

// Change adds a tool and says so.
func (s *Server) Change() {
	s.core.mu.Lock()
	s.core.grown++
	s.core.mu.Unlock()
	s.core.changed()
}

// reply is the way back for one request. It is JSON if there is only one
// message, and else a stream of events.
type reply struct {
	w      http.ResponseWriter
	asJSON bool

	mu   sync.Mutex
	died bool
}

func (r *reply) send(message any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	text := encode(message)
	if o, ok := message.(object); r.asJSON && ok && o["method"] == nil {
		r.w.Header().Set("Content-Type", "application/json")
		_, _ = r.w.Write(text) // nobody may be there any more
		return
	}
	if !r.asJSON {
		r.w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(r.w, "event: message\ndata: %s\n\n", text)
		_ = http.NewResponseController(r.w).Flush()
	}
}

func (r *reply) raw(text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.asJSON {
		r.w.Header().Set("Content-Type", "application/json")
	} else {
		r.w.Header().Set("Content-Type", "text/event-stream")
		text = strings.ReplaceAll(text, "\n", " ")
		if !strings.HasPrefix(text, "flour") {
			text = ": " + text
		}
	}
	_, _ = io.WriteString(r.w, text)
}

func (r *reply) die() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.died = true
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		s.post(w, r)
	case http.MethodGet:
		s.stream(w, r)
	case http.MethodDelete:
		s.journal.write("delete")
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *Server) known(w http.ResponseWriter, r *http.Request) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := r.Header.Get("Mcp-Session-Id")
	if !s.core.script.Sessions || s.sessions[id] {
		return true
	}
	status := http.StatusNotFound
	if s.core.script.Forgetful {
		status = http.StatusBadRequest
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":null,"error":{"code":-32000,"message":"no such session"}}`)
	return false
}

func (s *Server) post(w http.ResponseWriter, r *http.Request) {
	var m message
	if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	modern := r.Header.Get("Mcp-Protocol-Version") == NewVersion
	switch {
	case !modern && s.core.script.Era == "new":
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(encode(refusal(m.ID, -32022, "unsupported protocol version", object{"supported": []string{NewVersion}})))
		return
	case modern && r.Header.Get("Mcp-Method") != m.Method:
		http.Error(w, "the header names another method", http.StatusBadRequest)
		return
	case m.Method == "initialize" && s.core.script.Sessions:
		s.mu.Lock()
		s.made++
		id := fmt.Sprintf("visit-%d", s.made)
		s.sessions[id] = true
		s.mu.Unlock()
		w.Header().Set("Mcp-Session-Id", id)
	case !modern && m.Method != "initialize" && !s.known(w, r):
		return
	}
	if m.ID == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	back := &reply{w: w, asJSON: s.core.script.JSON && m.Method != "subscriptions/listen"}
	if m.Method == "subscriptions/listen" {
		stop := context.AfterFunc(s.until(ctx), cancel)
		defer stop()
	}
	s.core.handle(ctx, m, back)
	select {
	case <-s.core.silent:
		<-ctx.Done()
	default:
	}
	if back.died {
		panic(http.ErrAbortHandler)
	}
}

// until gives a context that ends when the streams break.
func (s *Server) until(ctx context.Context) context.Context {
	s.mu.Lock()
	broken := s.broken
	s.mu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	go func() {
		defer cancel()
		select {
		case <-broken:
		case <-ctx.Done():
		}
	}()
	return ctx
}

// stream is what the older versions have for news. Like many servers this one
// sends nothing at all, not even a header, before there is some.
func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	if s.core.script.JSON || s.core.script.Era == "new" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !s.known(w, r) {
		return
	}
	ctx := s.until(r.Context())
	back := &reply{w: w}
	stop := s.core.listen(back.send)
	defer stop()
	s.journal.write("listening")
	<-ctx.Done()
}
