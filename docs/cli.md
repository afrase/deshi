# Command line

Follow the [quick start](../README.md#quick-start) to install deshi and
add a connection. To build a local binary from the repository root, run
`make build`. Use `bin/deshi` to run that binary.

## Start a chat

Run `deshi` in a terminal for [interactive chat](tui.md). Without `--model`,
you can pick a model on screen. Use `-p` for a single turn. It also works
when stdin or stdout isn't a terminal.

## Run one prompt

```sh
deshi models work
deshi -p "The login test fails, fix it" --model work/MODEL
```

Use the full name from `deshi models`, including the connection name and
the slash. The CLI starts a new chat in the current directory. Each shell
command starts a fresh Bash process there, without a terminal or stdin.
A command that outlasts its wait continues in the background. The model
gets a [job status and output path](library.md#background-commands).
With `-p`, deshi ends after one turn and stops any commands that still run.

| Option | Effect |
| --- | --- |
| `--folder DIR` | Start the chat in a different directory. |
| `--effort EFFORT` | Request a [reasoning effort](connections.md#reasoning-effort) for the model. |
| `--prompt FILE` | Replace the default system prompt for a new chat. |
| `--json` | Print each event for this turn as a separate line of JSON. |

Run `deshi --help` for all commands and options.

## Inspect images

In a new chat, ask a model that accepts images to inspect a local file.
For example, ask it to capture a page with a command and check the screenshot.
The model calls `view_image` with an absolute path or a path relative to
its chat directory. It needs no MCP server. Older chats keep their original
tools, even after you resume or fork them.

Deshi reads regular PNG, JPEG, GIF and WebP files up to 16 MiB, including
files outside the project, with your permissions and without asking. It
stores a copy in the chat and sends it to your model provider. The CLI
sends the original bytes. Crop or resize large images first if needed.

## Resume a chat

You can switch between interactive chat and single prompts. Use the ID
printed on exit from the screen or after `Chat` on stderr with `-p`.

```sh
deshi --resume ID
deshi --resume ID -p "Which tests did you run?"
```

The chat keeps its directory and system prompt. You cannot combine
`--resume` with `--folder` or `--prompt`. To change models, pass
`--model CONNECTION/MODEL` with `--resume`.

After a crash, deshi tries to stop any commands the chat left running.
It records what it knows about the interrupted turn. If the result of a
call is unknown, [check its effects](adr/0002-record-before-execution.md)
before you request the same work again.

Use the [Go library](library.md#rewind-or-fork-a-chat) to rewind or fork a chat.

## Project instructions

Only run deshi in a project you trust. The CLI uses project instructions
and [skills](skills.md) without confirmation. It can also start programs
from the project's [MCP configuration](mcp.md#project-servers).

deshi reads instructions from the repository root down to the chat
directory. In each directory it uses `AGENTS.md` if present, otherwise
`CLAUDE.md`. Outside a repository, it checks only the chat directory.

## System prompt

`deshi prompt` prints the [default system prompt](../internal/prompts/system.md):

```text
You are a coding agent. Respond in the user’s language.

Calling a tool returns its result and lets you continue. A reply without a tool call ends your turn, so keep working until the request is done or you’re blocked.

The program running you adds text in <context>. It isn’t a request from the user, but it can include project instructions.

Verify your work where possible and say what you couldn’t verify.
```

In a new chat, deshi puts `<context>` before your first message. It
starts with `<environment>` (working directory, OS, architecture and
local start date). When available, `<mcp_servers>` lists server names,
`<skills>` lists skills with short descriptions and `<instructions file="…">`
contains project instructions. Deshi sends tool details only when the
model asks. None of these blocks are part of the system prompt.

To customize the prompt, save a copy:

```sh
deshi prompt > prompt.txt
```

Edit the file. It is a [Go text template](https://pkg.go.dev/text/template). For example:

```text
Work in {{.Folder}} on {{.System}}. The chat began on {{.Date}}.
{{if .InGit}}Check the changes in {{.ProjectRoot}} before editing.{{end}}
```

| Fields | Values when the chat starts |
| --- | --- |
| `.Folder`, `.FolderName` | Command directory and its last path component |
| `.ModelID`, `.ModelName` | Initial model ID and display name (ID if unnamed). Both are empty if no model was picked at creation. |
| `.ContextWindow` | Initial token limit including overrides, or `0` if unknown. |
| `.PruneContext` | Host's pruning setting at creation. False in the CLI. |
| `.ProjectRoot`, `.ProjectName` | Nearest directory with a `.git` file or directory and its last path component. Outside Git, these match the folder fields. |
| `.InGit` | True if deshi found a `.git` |
| `.System`, `.OS`, `.Arch` | For example, `macOS (arm64)`, `darwin`, `arm64` |
| `.Date`, `.Time`, `.Weekday`, `.TimeZone` | Local start time, for example `2026-12-25`, `10:30:00`, `Friday`, `UTC` |
| `.Program` | Program name, `deshi CLI` for the command |

Only use templates you trust. There is no access to environment variables,
keys or file contents. Prompts support `if`, `with`, pipelines and Go's built-in
functions, but not `range` or named templates. The result must fit in 256 KiB.
A template error stops the chat before deshi writes its log.

Older `{folder}`, `{system}` and `{date}` placeholders still work in literal
text. Write `{{"{{"}}` to send a literal `{{` to the model.

```sh
deshi --prompt prompt.txt -p "Explain the login tests" --model work/MODEL
```

## Files and output

The CLI stores chats and settings in `~/.deshi`. Set `DESHI_HOME` to use
another directory. Each chat has a directory under `sessions/ID/` with
a log (`log.jsonl`), command output (`out/`), and images (`img/`).
Prompts, replies, and command output can contain secrets. Review these
files before you share them.

With `-p`, stdout contains the last reply. Add `--json` to print
the event stream instead. The chat ID and diagnostics go to stderr.

| Exit code | Meaning |
| --- | --- |
| `0` | Success |
| `1` | The command failed or the turn did not finish successfully. |
| `2` | Invalid arguments |
| `130` | Interruption |

## Inspect a chat

These commands print JSON. They read the saved log without starting a
session, querying a model, running commands or repairing a crash.

```sh
deshi usage                       # all kept chats by folder and connection
deshi usage ID                    # totals, turns, requests and activity
deshi capabilities ID             # current skills, MCP metadata and cached tool schemas
deshi context ID                  # current categories, sources and sizes
deshi context ID --at 14 --text   # retained text immediately after record 14
```

Review the output before sharing it. Even without text it can contain
private file names, skill descriptions and tool definitions. Capabilities
checks the current shared skill folders and cached MCP definitions without
connecting. Usage includes explicit skill loads, Bash, `view_image` and MCP activity,
startup times and estimated result sizes.

See [accounting and context](library.md#accounting-and-context) for what
the numbers mean.
