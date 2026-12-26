package deshi

import (
	"cmp"
	"maps"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/afrase/deshi/internal/servers"
)

// userServers are the MCP servers of the user in one chat: those of their own
// file and those of the project that the chat is in.
type userServers struct {
	s     *Session
	shown atomic.Pointer[[]served] // nil: nobody has looked yet
	begun atomic.Int64             // how often somebody began to look

	mu           sync.Mutex
	last         int64            // the look that the rest is from
	own, project []servers.Server // as the files could last be read
	unsure       error            // why nobody knows which of project the user has turned off; nil: it is known
	all          []*userServer
	gone         map[string]<-chan struct{} // by name: closed when the last one that left is gone
	closed       bool
	leaving      sync.WaitGroup // of those that are being ended
}

// look reads the files again. A server that is new there can be used from now
// on, but isn't started. One that is gone or has changed is ended.
//
// It asks the host, so it must not run in the session's own goroutine.
func (us *userServers) look() {
	n := us.begun.Add(1)
	h, folder := us.s.h, us.s.first.Folder
	allowed := h.projectCounts(folder)
	us.mu.Lock()
	defer us.mu.Unlock()
	if us.closed || n < us.last { // somebody has seen a later state
		return
	}
	us.last = n
	// A file that can't be read is most likely being changed, so all stays.
	own, ownErr := h.servers.List()
	if ownErr != nil {
		h.config.Log.Warn("the user's tool servers could not be read", "chat", us.s.id, "error", ownErr)
	} else {
		us.own = own
	}
	if !allowed {
		us.project = nil
	} else if project, err := h.servers.Project(folder, h.user); err != nil {
		h.config.Log.Warn("a project's tool servers could not be read", "chat", us.s.id, "error", err)
		// If there are some beside the error, it is the user's file that is broken. Its
		// project's servers stay too, but none is called: see barred.
		if project == nil {
			err = cmp.Or(ownErr, us.unsure)
		}
		us.unsure = err
	} else {
		us.project, us.unsure = project, nil
	}
	us.have(slices.DeleteFunc(servers.Together(us.own, us.project), func(entry servers.Server) bool {
		return entry.Off || entry.Err != nil || us.s.hosts(entry.Name)
	}))
}

// barred says why a server of the project can't be called now: the user may have
// turned it off. It isn't ended for that, or an editor that saves the file in two
// steps would cost it all that it holds.
func (us *userServers) barred(u *userServer) error {
	us.mu.Lock()
	defer us.mu.Unlock()
	if us.unsure == nil || u.s.h.projectFolder(u.entry) == "" {
		return nil
	}
	return &serverError{u.entry.Name, " can't be called until it is known again if the user has turned it off: " + us.unsure.Error(), us.unsure}
}

// have makes these the servers of the chat. The caller holds the lock.
func (us *userServers) have(entries []servers.Server) {
	h := us.s.h
	before := slices.Clone(us.all)
	us.all = nil
	for _, entry := range entries {
		i := slices.IndexFunc(before, func(u *userServer) bool { return u.entry.Name == entry.Name })
		if i >= 0 && before[i].stays(entry) {
			us.all = append(us.all, before[i])
			before = slices.Delete(before, i, i+1)
			continue
		}
		mark, err := h.servers.Mark(entry)
		if err != nil {
			h.config.Log.Warn("a change of a tool server can't be told from now on", "chat", us.s.id, "server", entry.Name, "error", err)
		}
		u := newUserServer(us.s, entry, mark)
		// One that was turned off may still be ending when it is turned on again.
		u.after = us.gone[entry.Name]
		if i >= 0 {
			u.after = before[i].gone
			if o := before[i].offers(); o.entry == mark { // only a key is another one
				u.offer = o
			}
		}
		us.all = append(us.all, u)
	}
	maps.DeleteFunc(us.gone, func(_ string, gone <-chan struct{}) bool {
		select {
		case <-gone:
			return true
		default:
			return false
		}
	})
	for _, u := range before {
		us.gone[u.entry.Name] = u.gone
		us.leaving.Go(func() { us.s.protect(u.close) })
	}
	us.remember()
	shown := make([]served, len(us.all))
	for i, u := range us.all {
		shown[i] = served{u, u.entry.Name}
	}
	us.shown.Store(&shown)
}

// stays says whether a server is still the one that is written down as entry.
// Another timeout is no reason to end it.
func (u *userServer) stays(entry servers.Server) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if !u.entry.Runs(entry) {
		return false
	}
	u.entry.Timeout = entry.Timeout
	return true
}

// remember gives the servers that this chat has never reached the tools that
// they had when another chat or a check reached them.
func (us *userServers) remember() {
	var unknown []*userServer
	var entries []servers.Server
	for _, u := range us.all {
		if !u.offers().listed {
			unknown, entries = append(unknown, u), append(entries, u.entry)
		}
	}
	if len(unknown) == 0 {
		return
	}
	lists, err := us.s.h.servers.Tools(entries)
	if err != nil {
		us.s.h.config.Log.Warn("the kept tools of the servers could not be read", "chat", us.s.id, "error", err)
	}
	for i, u := range unknown {
		if lists[i] == nil {
			continue
		}
		u.mu.Lock()
		if !u.offer.listed { // it may have said it itself by now
			u.offer.know(*lists[i])
			u.offer.kept = true
		}
		u.mu.Unlock()
	}
}

// close ends all servers and returns when they are gone.
func (us *userServers) close() {
	us.mu.Lock()
	first := !us.closed
	us.closed = true
	if first {
		us.have(nil)
	}
	us.mu.Unlock()
	us.leaving.Wait()
}

// any says whether there are some that may have to be ended.
func (us *userServers) any() bool {
	shown := us.shown.Load()
	return shown != nil && len(*shown) > 0
}

// hosts says whether the host has given a server of that name. It is meant then,
// whatever the user's files have.
func (s *Session) hosts(name string) bool {
	given := s.servers.Load()
	return given != nil && slices.ContainsFunc(*given, func(server served) bool { return servers.Alike(server.name, name) })
}

// projectCounts says whether the .mcp.json of a folder may be used.
func (h *Harness) projectCounts(folder string) bool {
	return h.config.ProjectServers == nil || h.config.ProjectServers(folder)
}

// serversChanged lets the open chats see a change of the files at once, so
// that a server that was removed ends now and not with the next message.
func (h *Harness) serversChanged() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, s := range h.open {
		if s.user.any() {
			go s.protect(s.user.look)
		}
	}
}
