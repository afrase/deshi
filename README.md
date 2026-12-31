# deshi

deshi (弟子, Japanese for *apprentice*) is a coding agent for macOS and Linux.
Run it from the terminal or [embed it in Go](docs/library.md).

The model uses Bash to read files, edit code, and run tests. It can inspect
[local images](docs/cli.md#inspect-images) with `view_image` and call tools
on your [MCP servers](docs/mcp.md). Each chat has an append-only
log, so deshi can recover after a crash without repeating a command or
tool call.

deshi supports OpenAI Responses, Anthropic Messages, and OpenAI Chat
Completions. The project is in early development, so the Go API and log
format may change.

## Quick start

Install `deshi` with Homebrew on macOS or Linux. You also need Bash.

```sh
brew install afrase/tap/deshi
```

If Homebrew asks you to trust the formula, run
`brew trust --formula afrase/tap/deshi` and repeat the install.

Or install with Go 1.26 or later:

```sh
go install github.com/afrase/deshi/cmd/deshi@latest
```

Replace `ADDRESS` with the base URL of your provider or compatible server.
You can include or omit the final `/v1`.

`connect add` prompts for your API key and saves it in the system key store.
To [use an environment variable](docs/connections.md#add-or-update-a-connection),
add `--key-env VARIABLE`. Set `DESHI_CATALOG=off` to skip the
[models.dev catalog](docs/connections.md#public-catalog).
To use a ChatGPT plan instead of a key, see
[Use a ChatGPT plan](docs/connections.md#use-a-chatgpt-plan).

```sh
deshi connect add work --url ADDRESS
deshi models work
```

> [!WARNING]
> deshi runs commands and calls tools with your permissions, without asking.
> The CLI can start programs from the project's `.mcp.json` automatically.
> Use a trusted project you can restore. Chat logs can contain secrets.

Run `deshi` in your project to open the [interactive chat](docs/tui.md).
Pick a model, type a message and press Enter. Type `/help` for commands.

```sh
deshi
```

For a script or a single turn, use `-p`. Replace `work/MODEL` with a name
from the list.

```sh
deshi -p "The login test fails, fix it" --model work/MODEL
```

With `-p`, deshi prints the last reply to stdout and the chat ID to stderr.
Use that ID to continue in either mode.

```sh
deshi --resume ID
deshi --resume ID -p "Which tests did you run?"
```

To build from a checkout, run `make build` and use `bin/deshi`. The
[command](cmd/go.mod) has its own Go module, so embedding the library
doesn't pull in Bubble Tea or other terminal dependencies.

## Documentation

| Guide | What it covers |
| --- | --- |
| [Command line](docs/cli.md) | Prompts, project instructions, JSON output, and exit codes |
| [Terminal UI](docs/tui.md) | Interactive chat, model selection, key bindings, and steering |
| [Connections and models](docs/connections.md) | API keys, ChatGPT plans, model selection, limits, and the public catalog |
| [MCP servers](docs/mcp.md) | Local and remote tools, project settings, and sign-in |
| [Skills](docs/skills.md) | Task instructions and slash commands |
| [Go library](docs/library.md) | Sessions, events, custom tools, rewinds, and forks |
| [Built-in prompts](internal/prompts) | System and compaction prompts, tool descriptions, and notes for the model |
| [Architecture decisions](docs/adr/README.md) | Chat history, crash recovery, tools, models, and concurrency |

## License

[MIT](LICENSE)
