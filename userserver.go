package deshi

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	client "github.com/afrase/deshi/internal/mcp"
	"github.com/afrase/deshi/internal/servers"
)

const (
	// maxIdle is how long a server is kept after its last call. What it holds for
	// the chat, as a page in a browser, is gone then.
	maxIdle = 30 * time.Minute
	// maxSilence is for a server without a timeout of its own.
	maxSilence = 5 * time.Minute
)

// userServer is one of the user's MCP servers in one chat. It is reached at the
// first call or look, never before, and no other chat uses that connection.
type userServer struct {
	s     *Session
	mark  string          // of its entry, for the log
	after <-chan struct{} // closed when the one whose place it takes is gone; nil: there was none

	ctx   context.Context //nolint:containedctx // it ends a start when the server is given up
	leave context.CancelFunc
	gate  chan struct{} // holds a word while somebody connects
	gone  chan struct{} // closed when nothing is left of it

	learning sync.Mutex // held while a list is taken in and kept

	mu     sync.Mutex
	entry  servers.Server
	offer  offer
	conn   *client.Client // nil if there is none
	ending *client.Client // the one before, which may not have ended yet
	busy   int            // who uses it now
	uses   int            // how often it was used
	called bool           // the model has called it before the call that is under way
	begun  bool           // a call was made over conn
	forgot bool           // the model has to hear that what it held before conn is gone
}

func newUserServer(s *Session, entry servers.Server, mark string) *userServer {
	u := &userServer{
		s: s, mark: mark, entry: entry, gate: make(chan struct{}, 1), gone: make(chan struct{}),
		offer: offer{name: entry.Name, entry: mark},
	}
	u.ctx, u.leave = context.WithCancel(context.Background())
	return u
}

// Name is that of its entry.
func (u *userServer) Name() string { return u.offers().name }

// Tools gives what is known without a connection.
func (u *userServer) Tools(context.Context) (about string, tools []Tool, err error) {
	o := u.offers()
	return o.about, o.tools, nil
}

func (u *userServer) offers() offer {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.offer
}

// Call is callAlive for those who don't care for signs of life.
func (u *userServer) Call(ctx context.Context, tool string, arguments json.RawMessage) (ToolResult, error) {
	return u.callAlive(ctx, tool, arguments, func() {})
}

func (u *userServer) silence() time.Duration {
	u.mu.Lock()
	defer u.mu.Unlock()
	return cmp.Or(u.entry.Timeout, maxSilence)
}

// callAlive sends a call once at most. An error that is a notRunError says that
// nothing was done.
func (u *userServer) callAlive(ctx context.Context, tool string, arguments json.RawMessage, alive func()) (ToolResult, error) {
	over := u.use()
	defer over()
	var result client.Result
	for again := false; ; again = true {
		conn, err := u.connect(ctx)
		if err != nil {
			return ToolResult{}, notRunError{err}
		}
		u.begin()
		result, err = conn.Call(ctx, tool, arguments, alive)
		if err == nil {
			break
		}
		wrong, ok := errors.AsType[*client.Error](err)
		if !ok || !wrong.NotRun {
			return ToolResult{}, err
		}
		ended := false
		select {
		case <-conn.Done():
			ended = true
		default:
		}
		// It ended before the call was on its way, as one does that hung after the call
		// before. Any answer means that the server has seen this one.
		if ended && wrong.Status == 0 && !again && ctx.Err() == nil {
			continue
		}
		if wrong.WantsSignIn() {
			u.retire(conn) // the next one is made with the key that there is then
		}
		return ToolResult{}, notRunError{u.troubled(err, ": ")}
	}
	r := ToolResult{Text: result.Text, Failed: result.Failed, lost: u.lost()}
	for _, f := range result.Files {
		r.Images = append(r.Images, Image(f))
	}
	if o := u.offers(); result.BadArguments {
		if i := o.find(tool); i >= 0 {
			r.Text = above(r.Text, o.tools[i].explained(o.name).text)
		}
	}
	return r, nil
}

// knows says whether the model has called the server before, as its log has it.
func (u *userServer) knows(called bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.called = called
}

// begin is for a call that goes out now. The first one over a connection finds
// nothing of what the server held for those before.
func (u *userServer) begin() {
	u.mu.Lock()
	defer u.mu.Unlock()
	if !u.begun {
		u.begun, u.forgot = true, u.called
	}
}

// lost gives what the model has to hear of that with an answer, once.
func (u *userServer) lost() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	forgot := u.forgot
	u.forgot = false
	switch {
	case !forgot:
		return ""
	case u.entry.Kind == servers.Remote:
		return "The connection is a new one: what the server held for the one before may be gone"
	default:
		return "The server was started anew: what it held before is gone"
	}
}

// reach gives the tools as the server has them now. One that isn't known may be
// new, so the server is asked once more for it. "" is for none in particular.
func (u *userServer) reach(ctx context.Context, tool string) (offer, error) {
	over := u.use()
	defer over()
	conn, err := u.connect(ctx)
	if err != nil {
		return u.offers(), err
	}
	o := u.offers()
	if tool == "" || o.find(tool) >= 0 {
		return o, nil
	}
	if err := conn.Refresh(ctx); err != nil {
		return o, u.troubled(err, " gave no list of its tools: ")
	}
	u.learn(conn)
	return u.offers(), nil
}

// use is to be called when the server is used, and what it gives when that is
// over. If nobody uses it again for a while it is ended.
func (u *userServer) use() (over func()) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.busy++
	return func() {
		u.mu.Lock()
		defer u.mu.Unlock()
		u.busy--
		u.uses++
		uses := u.uses
		if u.conn != nil {
			u.s.h.clock.after(maxIdle, func() { u.s.protect(func() { u.rest(uses) }) })
		}
	}
}

// rest ends the connection if the server wasn't used since.
func (u *userServer) rest(uses int) {
	u.mu.Lock()
	conn := u.conn
	idle := conn != nil && u.busy == 0 && u.uses == uses
	if idle {
		u.conn, u.ending = nil, conn
	}
	u.mu.Unlock()
	if idle {
		conn.Close()
	}
}

// retire gives up a connection. The next to need one makes it anew.
func (u *userServer) retire(conn *client.Client) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.conn == conn {
		u.conn, u.ending = nil, conn
	}
}

// connect gives the connection that there is, or makes one.
func (u *userServer) connect(ctx context.Context) (*client.Client, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(u.ctx, cancel) //nolint:contextcheck // that of the server is another one, and ends this too
	defer stop()
	select {
	case u.gate <- struct{}{}:
	case <-ctx.Done():
		return nil, u.calledOff(ctx)
	}
	defer func() { <-u.gate }()
	if ctx.Err() != nil { // both may have come at once
		return nil, u.calledOff(ctx)
	}
	if conn := u.current(); conn != nil {
		return conn, nil
	}
	// Two at once could be in each other's way, as over a port.
	if u.after != nil {
		select {
		case <-u.after:
		case <-ctx.Done():
			return nil, u.calledOff(ctx)
		}
	}
	u.mu.Lock()
	entry, ending := u.entry, u.ending
	u.mu.Unlock()
	if ending != nil {
		ending.Close()
	}
	conn, err := u.s.h.connect(ctx, entry, u.s.h.config.Env(u.s.id), u.s.first.Folder, func() { u.changed() })
	if err != nil {
		return nil, err
	}
	u.mu.Lock()
	u.conn, u.ending, u.begun, u.forgot = conn, nil, false, false
	u.mu.Unlock()
	u.learn(conn)
	return conn, nil
}

func (u *userServer) calledOff(ctx context.Context) error {
	if u.ctx.Err() != nil {
		return &serverError{server: u.Name(), what: " is no longer available"}
	}
	return ctx.Err()
}

// current gives the connection if it still holds.
func (u *userServer) current() *client.Client {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.conn == nil {
		return nil
	}
	select {
	case <-u.conn.Done():
		u.conn, u.ending = nil, u.conn
	default:
	}
	return u.conn
}

// changed is called when the server says that it has other tools. A connection
// that isn't there yet is asked as soon as it is.
func (u *userServer) changed() {
	u.mu.Lock()
	conn := u.conn
	u.mu.Unlock()
	if conn != nil {
		u.s.protect(func() { u.learn(conn) })
	}
}

// learn takes in what a connection has told, and keeps it for the other chats
// and for those to come.
func (u *userServer) learn(conn *client.Client) {
	u.learning.Lock()
	defer u.learning.Unlock()
	u.mu.Lock()
	if u.conn != conn {
		u.mu.Unlock()
		return
	}
	u.offer.know(listOf(conn))
	u.offer.kept = false
	entry := u.entry
	u.mu.Unlock()
	if u.ctx.Err() == nil {
		u.s.h.keepTools(entry, conn)
	}
}

// close ends the server and returns when nothing is left of it. It is called
// once. Whoever wants to connect after that is told that it is gone.
func (u *userServer) close() {
	defer close(u.gone)
	u.leave()
	u.gate <- struct{}{} // for good; a start that is under way ends first
	u.mu.Lock()
	open := []*client.Client{u.conn, u.ending}
	u.mu.Unlock()
	for _, conn := range open {
		if conn != nil {
			conn.Close()
		}
	}
	if u.after != nil {
		<-u.after
	}
}

// troubled puts the server's name before what a connection says of a failure.
func (u *userServer) troubled(err error, between string) error {
	u.mu.Lock()
	entry := u.entry
	u.mu.Unlock()
	return troubled(entry, err, between)
}

// notRunError says that a call surely did nothing.
type notRunError struct{ error }

func (e notRunError) Unwrap() error { return e.error }

// serverError is a failure of a server, in words for the user and the model.
type serverError struct {
	server string
	what   string // it goes on from the name
	cause  error
}

func (e *serverError) Error() string { return e.server + e.what }

func (e *serverError) Unwrap() error { return e.cause }

func troubled(server servers.Server, err error, between string) error {
	wrong, ok := errors.AsType[*client.Error](err)
	if !ok || !wrong.WantsSignIn() {
		return &serverError{server.Name, between + err.Error(), err}
	}
	for name := range server.Headers {
		if strings.EqualFold(name, "Authorization") { // no sign-in would change that
			return &serverError{server.Name, " did not take the key in its headers (HTTP 401)", err}
		}
	}
	return &SignInError{Server: server.Name, cause: err}
}

// connect reaches a server that is written down as entry. A program runs in
// folder, an absolute path.
//
// A sign-in belongs in here: its transport goes into Wrap and brings the token,
// and h.servers.Account names the place of that in the key store.
func (h *Harness) connect(ctx context.Context, entry servers.Server, env []string, folder string, changed func()) (*client.Client, error) {
	filled, err := entry.Fill(env)
	if err != nil {
		return nil, &serverError{entry.Name, " can't be used: " + err.Error(), err}
	}
	config := client.Config{Client: "deshi", Version: version(), Secrets: filled.Secrets(), Changed: changed}
	between := " can't be reached: "
	if filled.Kind == servers.Remote {
		config.URL, config.Headers = filled.URL, filled.Headers
	} else {
		between = " did not start: "
		config.Command, config.Args, config.Dir, config.Env = filled.Command, filled.Args, folder, slices.Clone(env)
		for _, name := range slices.Sorted(maps.Keys(filled.Env)) {
			config.Env = append(config.Env, name+"="+filled.Env[name])
		}
	}
	conn, err := client.Connect(ctx, config)
	if err != nil {
		return nil, troubled(entry, err, between)
	}
	return conn, nil
}

// version is that of this library in the program, as a server is told it.
func version() string {
	const path = "github.com/afrase/deshi"
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	for _, m := range append(info.Deps, &info.Main) {
		if m.Path == path && m.Version != "" {
			return m.Version
		}
	}
	return "unknown"
}

func listOf(conn *client.Client) servers.Tools {
	list := servers.Tools{About: conn.About()}
	for _, t := range conn.Tools() {
		list.Tools = append(list.Tools, servers.Tool(t))
	}
	return list
}

// keepTools keeps what a server has told, for the notes of all chats.
func (h *Harness) keepTools(entry servers.Server, conn *client.Client) {
	if err := h.servers.KeepTools(entry, listOf(conn)); err != nil {
		h.config.Log.Warn("the tools of a server could not be kept", "server", entry.Name, "error", err)
	}
}
