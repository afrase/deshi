# Terminal UI

`deshi-tui` shows a chat on one screen: replies as they arrive, commands
and their output, background jobs, context and cost. It uses the same
connections, chats and settings as the [CLI](cli.md).

## Build and run

You need Go 1.26 or later, Bash and a checkout of this repository. The
UI is a [separate Go module](../tui/go.mod) built against the library in
the same checkout, so `go install ...@latest` doesn't work for it.

```sh
make tui                                   # writes bin/deshi-tui
go run ./cmd/deshi connect add work --url ADDRESS
bin/deshi-tui --folder /path/to/project
```

Skip `connect add` if `deshi models` already lists your models. Without
`--model`, the UI starts with a list to pick from.

> [!WARNING]
> deshi runs commands and calls tools with your permissions, without asking.
> Your first message can also start programs from the project's
> [`.mcp.json`](mcp.md#project-servers). The UI names them when it opens a
> chat. Use a trusted project you can restore.

| Option | Effect |
| --- | --- |
| `--model CONNECTION/MODEL` | Start with this model. |
| `--effort EFFORT` | Request a [reasoning effort](connections.md#reasoning-effort). |
| `--folder DIR` | Start the chat in a different directory. |
| `--resume ID` | Continue a chat in its own directory. |

To try it without touching your saved chats, set `DESHI_HOME` to an empty
directory for both `connect add` and `deshi-tui`. As in the CLI,
`DESHI_CATALOG=off` skips the [public catalog](connections.md#public-catalog).
Otherwise the UI refreshes a copy over a day old when it starts.

## Keys

| Key | Action |
| --- | --- |
| Enter | Send a message, or steer the running turn |
| Shift+Enter, Alt+Enter, Ctrl+J | Add a line |
| Esc | Stop the turn. A message still waiting returns to the input. |
| Up, Down, Page Up, Page Down | Scroll. Up and Down first move within the input. |
| Tab | Select a tool result. Up and Down move, Enter expands it, Esc returns to the input. |
| Ctrl+O | Expand or collapse all tool results and reasoning |
| Ctrl+C | Clear the input or stop the turn. Press twice when idle to quit. |

## Commands

| Command | Action |
| --- | --- |
| `/model [CONNECTION/MODEL]` | Choose a model. In the list, type to filter and press Ctrl+R to ask the servers again. |
| `/effort [LEVEL]` | Choose an effort. You can type a level the list lacks. |
| `/resume` | Open another chat |
| `/new` | Start a chat in the directory you launched from |
| `/jobs` | View a background command, or stop it with Ctrl+X |
| `/compact [HINT]` | [Shorten the chat](library.md#shorten-a-chat) |
| `/continue` | Go on after a failure or a stop |
| `/help`, `/quit` | List the keys, or quit |

Other slash commands load a [skill](skills.md). The model and effort can
change only between turns. Quitting stops every command the chat started,
so `/new` and `/resume` wait until you stop background jobs.

## Status line

The last line shows the state, model, effort, context and cost. The context
size is an estimate. An amount after `about` comes from
[token prices](connections.md#token-prices), and any other amount from the
server. `cost unknown` means neither had a price.

## Development

```sh
make tui-test    # vet and tests with the race detector, against the fake server
make tui-lint
```

The tests use temporary homes and need no key or network.
