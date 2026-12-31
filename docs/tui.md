# Interactive chat

Run `deshi` in a terminal to see replies as they arrive, inspect commands
and their output, and steer a running turn. The same binary runs
[single prompts](cli.md#run-one-prompt) with `-p`.

Follow the [quick start](../README.md#quick-start) to install deshi and add
a connection. Without `--model`, deshi opens a searchable model list.

```sh
deshi
deshi --folder /path/to/project --model work/MODEL
deshi --resume ID
```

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
| `--prompt FILE` | Replace the [system prompt](cli.md#system-prompt) for new chats. |
| `--resume ID` | Continue a chat in its own directory. |

To try it without touching your saved chats, set `DESHI_HOME` to an empty
directory for both `deshi connect add` and `deshi`.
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

Type `/` at the start of a message to see commands and skills for this
chat. Keep typing to filter by name. Use Up and Down to move, Enter to
choose, or Tab to complete the name and add arguments. Esc closes the
menu without clearing your text or stopping a running turn.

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

## Reading the screen

The header shows the chat directory and whether deshi is working. The input
box shows the model and effort above your message, and context and cost
below it. The bottom line shows keys for the current view. In `/help`, use
Up and Down to scroll and Esc to return.

Context size is an estimate. An amount after `about` comes from
[token prices](connections.md#token-prices), and any other amount from the
server. `cost unknown` means neither had a price.

## Development

From the repository root:

```sh
make build       # bin/deshi
make cmd-test    # CLI and screen tests with the race detector
```

The tests use temporary homes and need no key or network. The command is a
[separate module](../cmd/go.mod). Its [workspace](../cmd/go.work) selects
the library in the same checkout. `go install` with a version uses the
released library instead.

## Publishing a release

1. In GitHub, choose **Draft a new release**, create `vX.Y.Z` on `main`, then
   publish. Alternatively, push just the `vX.Y.Z` tag and let GoReleaser
   create the release and generate the notes.
2. Check the [Release workflow](../.github/workflows/release.yml). It creates
   the matching `cmd/vX.Y.Z` tag for `go install`, packages the command for
   macOS and Linux on arm64 and amd64, and uploads SHA-256 checksums. Only
   the latest stable release updates `afrase/tap/deshi`.

No version bump on `main` is needed. The workflow pins `cmd/go.mod` to
`vX.Y.Z` in a commit reachable only through `cmd/vX.Y.Z`. The binaries
use the library from the original checkout through `cmd/go.work`. A rerun
checks the existing command tag and never moves it.

The `tap` job uses the `homebrew` environment secret `HOMEBREW_TAP_SSH_KEY`.
It holds the write-enabled deploy key for `afrase/homebrew-tap`, shared
with Nushi. Rotate both projects’ environment secrets together. If only the
push fails, rerun the failed job to reuse the formula.
