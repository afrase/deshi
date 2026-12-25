package deshi

import (
	"encoding/json"

	"github.com/afrase/deshi/internal/mcp/signin"
)

// ProjectMCPServers gives the servers in the .mcp.json that counts for folder:
// the nearest one from there up to the top of the repository, or in no repository
// the one in folder itself. It doesn't ask Config.ProjectServers, so that can call
// it to see what it allows. None is started. Off has what the user has said
// with TurnProjectMCPServer. If that can't be read, they are there beside the error
// and can't be used.
func (h *Harness) ProjectMCPServers(folder string) ([]MCPServer, error) {
	return h.servers.Project(folder, h.user)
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
	defer h.serversChanged()
	return h.changeServer(name, h.projectAccount(folder), func() error {
		return h.servers.SaveProjectEntry(folder, h.user, name, entry)
	})
}

// DeleteProjectMCPServer takes a server out of the file that ProjectMCPServers
// reads for folder. Chats that use it lose it at once. A sign-in is forgotten as
// DeleteMCPServer does it, for other projects too, unless a server of the user's
// own has the same.
func (h *Harness) DeleteProjectMCPServer(folder, name string) error {
	defer h.serversChanged()
	return h.deleteServer(name, h.projectAccount(folder), func() error {
		return h.servers.RemoveProject(folder, h.user, name)
	})
}

// TurnProjectMCPServer turns a server of the project that folder is in on or off
// for this user alone. That is kept in the user's own file and never in the
// project's, for the folder of the .mcp.json, and it holds in all worktrees of the
// repository. It comes before an "enabled" in the project's file. Chats lose a
// server that is off at once. One of the user's own with the same name doesn't
// take its place.
func (h *Harness) TurnProjectMCPServer(folder, name string, on bool) error {
	defer h.serversChanged()
	return h.servers.TurnProject(folder, h.user, name, on)
}

// projectAccount is ownAccount for a server in the .mcp.json for folder. It gives
// none that a server of the user's own has too.
func (h *Harness) projectAccount(folder string) findAccount {
	return func(name string) (*signin.Account, error) {
		all, _ := h.servers.Project(folder, h.user) // whoever changes the file says what is wrong with it
		account, err := h.accountIn(all, name)
		if err != nil || account == nil {
			return nil, err
		}
		if own, err := h.ownAccount(name); err == nil && own == account {
			return nil, nil // the entry there still needs it
		}
		return account, nil
	}
}

// accountBut is ownAccount, but gives none that a server has too which chats in
// one of the folders may use from their project.
func (h *Harness) accountBut(folders []string) findAccount {
	return func(name string) (*signin.Account, error) {
		account, err := h.ownAccount(name)
		if err != nil || account == nil {
			return nil, err
		}
		for _, folder := range folders {
			all, _ := h.servers.Project(folder, h.user) // a file that can't be read gives nobody a server
			if theirs, err := h.accountIn(all, name); err == nil && theirs == account && h.projectCounts(folder) {
				return nil, nil
			}
		}
		return account, nil
	}
}
