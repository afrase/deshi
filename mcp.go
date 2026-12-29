package deshi

import (
	"context"
	"encoding/json"

	"github.com/afrase/deshi/internal/engine"
	"github.com/afrase/deshi/internal/servers"
)

type (
	// MCPServer is a tool server of the Model Context Protocol as it is written
	// down: in the user's own file, mcp.json in Config.Home, or in the .mcp.json of
	// a project. ${NAME} in it stands for a variable of the environment.
	//
	// Entry gives the original JSON, including unknown fields. Variables lists
	// the environment names it uses. Fill expands them, FillURL expands the
	// address alone, and SignsIn says whether browser sign-in is available.
	// Runs compares the settings that determine if a connection can be reused.
	//
	// Entry, Env, Headers, Args and URL may contain keys. Secrets lists values
	// to hide after expansion. It does not identify every possible key.
	MCPServer = servers.Server
	// MCPKind is how a server is reached.
	MCPKind = servers.Kind
	// MCPOAuth is what the user says of the sign-in to a server, which most need
	// nothing of. ClientSecret is a key like those in Headers.
	MCPOAuth = servers.OAuth
)

// The kinds.
const (
	MCPLocal  = servers.Local  // a program that is started here
	MCPRemote = servers.Remote // an address
)

// MCPHow is how it stands with a server, in words a program can act on.
type MCPHow = engine.MCPHow

// The states of a server.
const (
	MCPOff         = engine.MCPOff         // the user has turned it off
	MCPNotAllowed  = engine.MCPNotAllowed  // it is a project's, and Config.ProjectServers says no; Server.Off says if it is off too
	MCPNotChecked  = engine.MCPNotChecked  // nothing is known to be wrong with it, but nobody has asked it now
	MCPOK          = engine.MCPOK          // it was reached
	MCPFailed      = engine.MCPFailed      // it can't be used, and Err says why
	MCPNeedsSignIn = engine.MCPNeedsSignIn // Err is a *SignInError
)

// MCPState gives a Server, its status in How and any Err. Project means
// the entry came from .mcp.json. Tools is the last known list, nil if the
// server has never been reached with these settings. SignedIn means there
// is a sign-in to forget, not that it still works.
type MCPState = engine.MCPState

// MCPServers gives the servers that a chat in folder can use, and those that it
// can't with the reason. "" is for the user's own servers alone. No server is
// started or asked for this, so a host can call it whenever it shows them.
//
// Of two with one name only the project's is there, also if it is off, but not if
// its entry can't be used: ProjectMCPServers has all of the project's, and "" all
// of the user's. While Config.ProjectServers says no, both are there.
//
// If a file can't be read the error says why, and the servers of the other one
// are there beside it.
func (h *Harness) MCPServers(folder string) ([]MCPState, error) {
	return h.core.MCPServers(folder)
}

// SaveMCPServer adds a server to the user's own file, or changes the one of its
// name. What else is in the file stays, also in the server's entry what this
// version doesn't know. Its Source and its Err don't count. Every open chat has
// it from its next message on. With another address the user has to sign in again.
//
// One with an Err can be mended that way: give the server back with what is wrong
// put right. If the entry has something that MCPServer can't show, and nothing is
// given in its place, nothing is saved and the error says what it is.
func (h *Harness) SaveMCPServer(server MCPServer) error {
	return h.core.SaveMCPServer(server)
}

// SaveMCPEntry is SaveMCPServer for an entry as JSON, as it stands beside a name
// in the file: {"command": "...", "args": [...]}. It takes the place of the whole
// entry of that name, so what isn't in it any more is gone. MCPServer.Entry gives
// the one that there is. One that could not be used isn't saved.
func (h *Harness) SaveMCPEntry(name string, entry json.RawMessage) error {
	return h.core.SaveMCPEntry(name, entry)
}

// DeleteMCPServer takes a server out of the user's own file. Chats that use it
// lose it at once. A sign-in is forgotten, but the server isn't told: SignOut
// does that, if it is called before.
//
// A sign-in is for a name and an address, whichever file has them. So it stays if
// the project of one of these folders has the server too and may be used.
// Nobody looks at other projects: there the user has to sign in again.
func (h *Harness) DeleteMCPServer(name string, folders ...string) error {
	return h.core.DeleteMCPServer(name, folders...)
}

// TurnMCPServer turns one of the user's own servers on or off, and changes
// nothing else of it. Chats that use it lose it at once.
func (h *Harness) TurnMCPServer(name string, on bool) error {
	return h.core.TurnMCPServer(name, on)
}

// CheckMCPServers reaches the servers that MCPServers gives for folder, or only
// those with these names, and says how that went. They are ended again before it
// returns. What tools they have is kept, so that chats know them from then on. A
// server that is off or not allowed isn't started.
//
// The user's own programs run in an empty folder, and a project's in that of its
// .mcp.json. Each
// has a minute to start, since the first time it may have to be downloaded. The
// error is that of MCPServers, or of ctx if that is done first. What is wrong
// with a server is in its state.
func (h *Harness) CheckMCPServers(ctx context.Context, folder string, names ...string) ([]MCPState, error) {
	return h.core.CheckMCPServers(ctx, folder, names...)
}

// ProjectMCPServers gives the servers in the .mcp.json that counts for folder:
// the nearest one from there up to the top of the repository, or in no repository
// the one in folder itself. It doesn't ask Config.ProjectServers, so that can call
// it to see what it allows. None is started. Off has what the user has said
// with TurnProjectMCPServer. If that can't be read, they are there beside the error
// and can't be used.
func (h *Harness) ProjectMCPServers(folder string) ([]MCPServer, error) {
	return h.core.ProjectMCPServers(folder)
}

// SaveProjectMCPEntry is SaveMCPEntry for the project that folder is in. It
// changes the file that ProjectMCPServers reads. If there is none it makes one, at
// the top of the repository, or in folder if that is in none. The user's home
// folder and those above it are no project.
//
// The file is for everybody who works on the project, and for other agents: a
// "timeout" in it is in milliseconds, as MCPServer.Entry gives it, and an entry
// with a url and no type is saved with "type": "http", which some of them need.
// Nothing else is added. A server that the user has turned off there stays off.
//
// Whether chats may use what was saved is still for Config.ProjectServers to say.
func (h *Harness) SaveProjectMCPEntry(folder, name string, entry json.RawMessage) error {
	return h.core.SaveProjectMCPEntry(folder, name, entry)
}

// DeleteProjectMCPServer takes a server out of the file that ProjectMCPServers
// reads for folder. Chats that use it lose it at once. A sign-in is forgotten as
// DeleteMCPServer does it, for other projects too, unless a server of the user's
// own has the same.
func (h *Harness) DeleteProjectMCPServer(folder, name string) error {
	return h.core.DeleteProjectMCPServer(folder, name)
}

// TurnProjectMCPServer turns a server of the project that folder is in on or off
// for this user alone. That is kept in the user's own file and never in the
// project's, for the folder of the .mcp.json, and it holds in all worktrees of the
// repository. It comes before an "enabled" in the project's file. Chats lose a
// server that is off at once. One of the user's own with the same name doesn't
// take its place.
func (h *Harness) TurnProjectMCPServer(folder, name string, on bool) error {
	return h.core.TurnProjectMCPServer(folder, name, on)
}

// SignIn has the user sign in to an MCP server in the browser, and returns when
// that is done or has failed. folder and name are as in CheckMCPServers. Every
// chat can use the server from its next call on.
//
// open has to show the user an address, most often in the browser. It is one of
// the server's making, so it must never go through a shell. It begins with
// https://, or with http:// for a server on this machine, and there is no key in
// it. An error of open ends the sign-in. The browser comes back to a port of this
// machine, and the user has five minutes for that. ctx and Close end it sooner.
//
// What comes of it is in the system's key store, for this address of the server
// only. If the store can't take it the error is ErrNotKept, and the user is signed
// in until the program ends.
func (h *Harness) SignIn(ctx context.Context, folder, name string, open func(address string) error) error {
	return h.core.SignIn(ctx, folder, name, open)
}

// SignOut forgets the sign-in to an MCP server, here and in the key store, and
// tells the authorization server if that wants to know. folder and name are as in
// CheckMCPServers. Open chats lose it with their next call. After an error of the
// server it is forgotten all the same, but if the key store can't be read nothing
// changes: the tokens in it are what has to be taken back. That nobody was signed in is no error.
func (h *Harness) SignOut(ctx context.Context, folder, name string) error {
	return h.core.SignOut(ctx, folder, name)
}
