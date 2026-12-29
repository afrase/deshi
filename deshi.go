// Package deshi is a small coding agent to embed: it sends a chat to a
// model, runs the shell commands the model asks for, calls the tools that the
// program around it gives, and sends the results back.
package deshi

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/catalog"
	"github.com/afrase/deshi/internal/chatgpt"
	"github.com/afrase/deshi/internal/connect"
	"github.com/afrase/deshi/internal/keys"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/mcp/signin"
	"github.com/afrase/deshi/internal/servers"
	"github.com/afrase/deshi/internal/skills"
	"github.com/afrase/deshi/prompt"
)

// Config is what a Harness needs of the program around it.
type Config struct {
	// Home is the folder of the chats and connections, an absolute path. It
	// is made when it is needed.
	Home string
	// Env gives the environment as "NAME=value" for each command and each MCP
	// server of a chat, and for each key or header that names a variable.
	// session is "" where no chat is involved. nil is the program's own
	// environment. Of a connection's header, ${DESHI_SESSION} is always the
	// chat's id and never asked for here.
	Env func(session string) []string
	// Log gets what only a developer needs, never prompts, output or keys.
	// nil drops it.
	Log *slog.Logger
	// HTTP makes the requests; nil is a client of the harness's own.
	HTTP *http.Client
	// Program is the program's name, as others that use the same chats see it.
	Program string
	// Prompt gives a trusted Go text template for a new chat. nil uses
	// DefaultPrompt and "" gives no text. The chat and its forks keep
	// the result for good.
	Prompt func() string
	// System gives what a new chat tells the model of the program around it,
	// after the prompt. It is kept in the same way. nil or "" adds nothing.
	System func() string
	// Instructions appends text after System, with the same facts that Prompt
	// gets. A host can use prompt.Render for a user's own template. An error
	// stops Create before the chat is written.
	Instructions func(prompt.Data) (string, error)
	// Fit makes a picture that a tool gave small enough for a server, or fails if
	// it can't be read. The model gets the name of the file then. nil sends every
	// picture as it is.
	Fit func(Image) (Image, error)
	// ServerNames are those of the program's own tool servers. No MCP server in a
	// file can have one of them, or one that only looks different.
	ServerNames []string
	// ProjectServers says whether the servers in the .mcp.json of the project that
	// folder is in may be used. Those are programs that somebody else chose, so a
	// program may want to ask its user first: ProjectMCPServers gives them. It is
	// asked each time, also for each message of a chat, so an answer can be taken
	// back. It must not call MCPServers, which asks it. nil: always.
	ProjectServers func(folder string) bool
	// Catalog is the address of a public list of models, as ModelsDev. It says what
	// servers leave out of theirs. Refresh fetches it if the copy is over a day old. The
	// request says nothing of the user or the models, and it is never part of a turn. ""
	// is for no list: nothing is fetched, and a copy that is there isn't used.
	Catalog string
	// UseCatalog says whether the list may be used now. It is asked each time the
	// harness reads the list, not by a snapshot from CatalogEstimator. nil: always.
	UseCatalog func() bool
	// Cache is how long a chat is cached with a model that charges for writing to its
	// cache, where the connection says nothing. "" is CacheHour: a user goes away and
	// comes back. CacheMinutes is cheaper for a program that sends one message and ends.
	Cache Cache
}

// ModelsDev is the address of the list of https://models.dev, for Config.Catalog.
const ModelsDev = "https://models.dev/api.json"

// Harness has the chats and connections of one folder. It may be used by
// many at a time.
type Harness struct {
	config      Config
	connections *connect.Store
	servers     *servers.Store
	skills      *skills.Store
	user        string // the user's home folder, where no project is; "" if nobody knows it
	clock       clock
	refused     refusals
	catalog     *catalog.Store
	fetching    fetching

	keys   *keys.Store
	plans  *chatgpt.Service
	checks sync.WaitGroup // of the MCP servers, with the sign-ins and what renews them
	over   chan struct{}  // closed by Close, and ends them

	mu       sync.Mutex
	open     map[string]*Session        // by id
	accounts map[string]*signin.Account // at the MCP servers, by their name in the key store
	closed   bool
}

// halfDoneAge is how old the half of a fork is when nobody can be at work on
// it any more.
const halfDoneAge = 24 * time.Hour

// New makes a harness. Of the home folder it touches only what a crash left
// there long ago.
func New(c Config) (*Harness, error) {
	return newHarness(c, keys.ForHome(c.Home))
}

func newHarness(c Config, kept *keys.Store) (*Harness, error) {
	if !filepath.IsAbs(c.Home) {
		return nil, fmt.Errorf("the home folder %q is not an absolute path", c.Home)
	}
	if err := c.Cache.Check(); err != nil {
		return nil, err
	}
	if c.Env == nil {
		c.Env = func(string) []string { return os.Environ() }
	}
	if c.Log == nil {
		c.Log = slog.New(slog.DiscardHandler)
	}
	if c.HTTP == nil {
		c.HTTP = api.NewClient()
	}
	public, err := catalog.New(c.Home, c.Catalog, c.HTTP)
	if err != nil {
		return nil, err
	}
	user, _ := os.UserHomeDir()
	h := &Harness{
		user: user, config: c, catalog: public, keys: kept, connections: connect.New(c.Home, kept),
		servers: servers.New(c.Home, c.ServerNames...), skills: skills.New(c.Home, user), clock: realClock, over: make(chan struct{}),
		open: map[string]*Session{}, accounts: map[string]*signin.Account{},
	}
	h.plans = chatgpt.New(chatgpt.Host{Keys: kept, Folder: c.Home, HTTP: c.HTTP, Log: c.Log, Run: h.background})
	if err := log.RemoveHalfDone(h.sessions(), halfDoneAge); err != nil {
		c.Log.Warn("what a crash left of a fork could not be removed", "error", err)
	}
	return h, nil
}

// Info is what a list shows of a chat.
type Info struct {
	ID, Folder       string
	Title            string // the start of the first message
	Created, Updated time.Time
	From             string // the chat it was forked from; "" for none
}

func (h *Harness) sessions() string { return filepath.Join(h.config.Home, "sessions") }

// Create makes a new chat whose commands run in folder, an absolute path. It
// takes no message before a model is picked, here or with SetOptions.
func (h *Harness) Create(ctx context.Context, folder string, o Options) (*Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	folder, err := checkFolder(folder)
	if err != nil {
		return nil, err
	}
	var picked log.Options
	if o != (Options{}) {
		if _, picked, err = h.resolve(o, nil); err != nil {
			return nil, err
		}
	}

	system, err := h.config.systemText(folder, time.Now())
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, ErrClosed
	}
	l, first, err := log.Create(h.sessions(), log.Session{Folder: folder, System: system, Tools: tools()})
	if err != nil {
		return nil, err
	}
	records := []log.Record{first}
	if o != (Options{}) {
		var r log.Record
		r, err = l.Append(picked)
		records = append(records, r)
	}
	if err = errors.Join(err, l.Close()); err != nil {
		return nil, errors.Join(err, os.RemoveAll(l.Dir()))
	}
	return h.begin(l.Dir(), records), nil
}

// checkFolder gives the shortest form of a folder that commands can run in.
func checkFolder(folder string) (string, error) {
	folder = filepath.Clean(folder)
	info, err := os.Stat(folder)
	switch {
	case !filepath.IsAbs(folder):
		return "", fmt.Errorf("the folder %q is not an absolute path", folder)
	case err != nil:
		return "", err
	case !info.IsDir():
		return "", fmt.Errorf("%s is not a folder", folder)
	}
	return folder, nil
}

var idForm = regexp.MustCompile(`^\d{8}-\d{6}-[a-z0-9]{4}$`)

// dir is the folder of the chat with that id. Nothing else gets a path, since
// Delete removes the whole folder.
func (h *Harness) dir(id string) (string, error) {
	dir := filepath.Join(h.sessions(), id)
	if idForm.MatchString(id) {
		_, err := os.Stat(dir)
		if !errors.Is(err, fs.ErrNotExist) {
			return dir, err
		}
	}
	return "", fmt.Errorf("there is no chat %q", id)
}

// Open opens a chat again. A chat can be open only once at a time in one
// Harness. Other programs may have it open too, but only one works in it.
//
// If the program that worked in it last has crashed, Open ends what that one
// left running and writes the end of its turn. It starts nothing.
func (h *Harness) Open(ctx context.Context, id string) (*Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := h.dir(id)
	if err != nil {
		return nil, err
	}
	s, records, err := h.reopen(dir)
	if err != nil || openBooks(records).closed() {
		return s, err
	}
	// The chat can be read whatever comes of this. What is missing now, the
	// next message writes.
	err = s.ask(context.WithoutCancel(ctx), func() error {
		defer s.unload()
		return s.load()
	})
	if _, busy := errors.AsType[*BusyError](err); err != nil && !busy { // busy: it is no crash, the turn runs there
		h.config.Log.Warn("a chat could not be put in order after a crash", "chat", id, "error", err)
	}
	return s, nil
}

// reopen runs a session of the chat in dir as it is.
func (h *Harness) reopen(dir string) (*Session, []log.Record, error) {
	id := filepath.Base(dir)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, nil, ErrClosed
	}
	if h.open[id] != nil {
		return nil, nil, fmt.Errorf("the chat %s is open already", id)
	}
	l, records, err := log.Open(dir)
	if err != nil {
		return nil, nil, err
	}
	if err := l.Close(); err != nil {
		return nil, nil, err
	}
	if len(records) == 0 {
		return nil, nil, fmt.Errorf("the chat %s can't be read: %w", id, l.ReadOnly())
	}
	return h.begin(dir, records), records, nil
}

// begin runs a session. The caller holds the lock.
func (h *Harness) begin(dir string, records []log.Record) *Session {
	s := newSession(h, dir, records)
	h.open[s.id] = s
	go s.run()
	return s
}

func (h *Harness) forget(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.open, id)
}

// List gives the chats that work in folder, or all for "", the newest first.
func (h *Harness) List(ctx context.Context, folder string) ([]Info, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	chats, err := log.List(h.sessions(), folder)
	infos := make([]Info, len(chats))
	for i, c := range chats {
		infos[i] = Info(c)
	}
	return infos, err
}

// Delete removes a chat with all its files. It closes it first if it is open
// here. While another program works in it, the error is a *BusyError.
func (h *Harness) Delete(ctx context.Context, id string) error {
	dir, err := h.dir(id)
	if err != nil {
		return err
	}
	h.mu.Lock()
	s := h.open[id]
	h.mu.Unlock()
	if s != nil {
		if err := s.ask(ctx, s.free); err != nil && !errors.Is(err, ErrClosed) {
			return err
		}
		if err := s.Close(ctx); err != nil {
			return err
		}
	}
	lock, err := log.Acquire(dir, h.config.Program)
	if err != nil {
		return busy(err)
	}
	if l, records, err := log.Open(dir); err == nil {
		h.stopLeftovers(dir, openBooks(records).started) // of a program that crashed
		_ = l.Close()                                    // it was only read
	}
	return errors.Join(os.RemoveAll(dir), lock.Release())
}

// Close closes every open chat, as Session.Close does, all at once, and ends the
// checks of MCP servers and the sign-ins that go on.
func (h *Harness) Close(ctx context.Context) error {
	h.mu.Lock()
	if !h.closed {
		close(h.over)
	}
	h.closed = true
	open := make([]*Session, 0, len(h.open))
	for _, s := range h.open {
		open = append(open, s)
	}
	h.mu.Unlock()
	errs := make([]error, len(open)+1)
	var wait sync.WaitGroup
	for i, s := range open {
		wait.Go(func() { errs[i] = s.Close(ctx) })
	}
	wait.Go(func() { h.fetching.stop(ctx) })
	wait.Wait()
	checked := make(chan struct{})
	go func() {
		h.checks.Wait()
		close(checked)
	}()
	select {
	case <-checked:
	case <-ctx.Done():
		errs[len(open)] = ctx.Err()
	}
	return errors.Join(errs...)
}
