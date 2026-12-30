# MCP servers

deshi can call tools on local and remote servers that use the
[Model Context Protocol](https://modelcontextprotocol.io).

> [!WARNING]
> The CLI can start programs from a project's `.mcp.json` without asking.
> Inspect the file before you run a prompt or check a server.
> Use `deshi mcp list` to see the servers without starting them.

## Add a server

Save your servers in `~/.deshi/mcp.json` or `$DESHI_HOME/mcp.json`.
Use `command` for a local program or `url` for a remote server.

```json
{
  "mcpServers": {
    "garden": {"command": "garden-server", "args": ["--read-only"], "env": {"GARDEN_KEY": "${GARDEN_KEY}"}},
    "bakery": {"url": "https://bakery.example/mcp", "headers": {"Authorization": "Bearer ${BAKERY_KEY}"}}
  }
}
```

Use environment variables for secrets. deshi replaces `${NAME}` with the
variable's value. Use `${NAME:-WORD}` to supply a default if the variable
is missing.

Add `"enabled": false` to disable a server. The `"timeout"` field limits how
long a call can go without progress. The default is 300 seconds. Even
with progress, a call can take at most one hour.

## Project servers

deshi uses the nearest `.mcp.json` between the chat directory and the
repository root. Outside a repository, it checks only the chat directory.
Files in your home directory or above it never count as project files.

Project files use the same `mcpServers` object as your personal file.
A project server takes precedence over a personal server with the same
name. Local project servers run in the directory that contains `.mcp.json`.
In that file, `${CLAUDE_PROJECT_DIR}` refers to this directory.

| File | Scope | Unit for `timeout` |
| --- | --- | --- |
| `~/.deshi/mcp.json` | Your servers | Seconds |
| `.mcp.json` | Project servers | Milliseconds |

To disable a project server for yourself, add a `projectServers` field
beside `mcpServers` in your personal file. This example disables `pond`
for the project at `/home/ida/garden`.

```json
{
  "projectServers": {"/home/ida/garden": {"pond": false}}
}
```

Use the absolute path of the directory that contains `.mcp.json`. For a
Git worktree, use the corresponding path in the main worktree. The
setting applies to all worktrees and leaves the project file unchanged.

## List and check servers

```sh
deshi mcp list             # what a chat in this folder can use; starts nothing
deshi mcp check [NAME]     # starts them, and says how many tools each has or what is wrong
deshi mcp login NAME       # signs you in to a server that wants it, in the browser
deshi mcp logout NAME      # forgets that, and tells the server
```

Use `deshi mcp check` to check all enabled servers. To check only one,
give its name, as in `deshi mcp check garden`. A check connects to the
server and reads its tool list.

The first message lists server names, even for servers you already checked.
The model can use `mcp` to list a server's tools and then inspect a tool's
full description and input schema. Neither lookup runs a tool. Changes to
servers and their tools take effect with the next message in open chats.

Each chat connects to a server the first time the model inspects or
calls it. deshi closes the connection when the chat closes, the server
configuration changes, or the server stays idle for 30 minutes. If the
server loses its state, deshi tells the model.

## Sign in to a server

If a call or check reports that a server needs a login, run
`deshi mcp login NAME`. The browser must run on the same machine.
A failed call or check never opens it automatically. After login, even
open chats can use the server on the next call.

deshi stores credentials for the server's current address in the system
key store and renews them automatically. A different address requires
a new login. Without a key store, the login lasts only until the command
exits. If you supply an `Authorization` header, deshi uses it and skips
browser login for that server.

Most servers need no OAuth settings. If a server does not support automatic
client registration, register a client with the callback URL
`http://localhost:8765/callback`. Add the client details under `mcpServers`.

```json
{
  "mcpServers": {
    "mill": {
      "url": "https://mill.example/mcp",
      "oauth": {"clientId": "CLIENT", "clientSecret": "${MILL_SECRET}", "callbackPort": 8765}
    }
  }
}
```

In the `oauth` object, use `"scopes"` to override the server's suggested
scopes. Separate the scopes with spaces. Use `"authServerMetadataUrl"`
to specify the URL of the authorization server's metadata.

See [MCP in a Go program](library.md#manage-mcp-servers) to control
which project servers a chat can use.
