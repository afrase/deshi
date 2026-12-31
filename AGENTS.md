# AGENTS.md

A coding agent as a Go library (`deshi`) and a command (`cmd/deshi`), for macOS and Linux.

## Rules of the code

- **The log is the only truth.** A record is written before anything acts on it, and what the model is sent is built from the log alone. A request has the same bytes when it is built again from the same log and the same connection.
- **Nothing the model was sent changes later.** Only a compaction, a halving and a rewind change it, and each is a record.
- **A command is never run twice** by the harness, whatever crashed. Nor is a tool of a server ever called twice. The process of a command waits behind a gate (`internal/shell/gate.go`) until its record is on the disk, so what the log doesn't know never ran.
- **The harness owns what the model sees. Each host, such as the terminal UI or Nushi, owns what the user sees.** A host shouldn't have to parse text formatted for the model to find what to show: an event has fields of its own for that.
- **The tools of a chat never change**: a change would make earlier reasoning invalid. What comes and goes is told in notes.
- **No model names, price tables or lists of servers** in the code. What differs comes from the server's model list or the connection's settings, and where those are silent from a public list (`Config.Catalog`) that is fetched, never built in.
- **One goroutine owns a session.** Others report to it, and each recovers from a panic, also in the code of the host.
- **An embedded library stays in its place**: never the program's working folder, environment, signals, default HTTP client or default logger.
- **A key is never logged**, put in an error, an event or a file, or passed as an argument.
- Dependencies: the standard library, `golang.org/x/sys`, and what the Linux key store needs. No MCP or vendor SDK. The command in `cmd` is a module of its own: what it needs stays out of the root `go.mod`, and it uses only the public API.

## Where to look

- The root package is the public API. `deshi.go` and `session.go` forward to `internal/engine/harness.go` and `internal/engine/session.go`. The command is in `cmd/deshi`, with its interactive screen in `cmd/internal/tui`.
- In `internal/engine`, follow a turn from `turn.go` to `request.go`. `internal/attempt` handles model refusals. `internal/api` speaks to model servers.
- `internal/log` stores the records. `internal/view` builds the model’s view, `internal/notes` prepares updates about commands, skills and tools, and `internal/report` builds context and spending reports.
- In `internal/engine`, `tool*.go` and `mcp*.go` connect the session to tools. `internal/mcp` speaks the protocol, `internal/mcp/signin` handles sign-in, and `internal/servers` stores server settings.

## Working here

- Idiomatic Go. Comments say why, in short plain sentences. Source files stay near 400 lines.
- Tests run against the scripted server in `fake`, with no network and no key, in a temporary home. No fixed sleeps: wait for the event.
- Sample data is invented. A made-up key that has a vendor's shape is joined from two strings at run time.
- Run the tests of the code you changed (`go test ./internal/api/...`, or `make cmd-test`), or push and let GitHub Actions check it. Run the full `make check` only when the user asks for it.
- CI runs on Linux. It compiles the macOS tests but can't run them. For macOS changes, run the affected tests on a Mac (`make test` for both suites).
- Commits: one change each, subject `area: what changed`, at most 72 characters, no trailers.
