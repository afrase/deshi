# Embed deshi in Go

Add deshi to a Go module that uses Go 1.26 or later.

```sh
go get github.com/afrase/deshi
```

Import `github.com/afrase/deshi`. A `deshi.Harness` manages connections
and chats in one directory. A `deshi.Session` represents one open chat.
The library leaves your working directory, environment, signal handlers,
default HTTP client, and default logger unchanged.

Use `go doc deshi.Session` and `go doc deshi.Harness` for the methods.
For some values, `go doc` shows a type alias. The links below point to
the field definitions. Use the `deshi` names in your code.

## Start a turn

Set `Config.Home` to an absolute path. To reuse a [CLI connection](connections.md),
use the full path to the CLI's home directory, normally `~/.deshi`.
You can also use `harness.SaveConnection` and `harness.SetKey` to
configure a connection in your program.

This sketch assumes a connection named `work` and a `context.Context`
named `ctx`. Replace both paths and the model ID. Check each error before
you proceed.

```go
harness, err := deshi.New(deshi.Config{Home: "/absolute/folder", Program: "bakery"})
// ...
chat, err := harness.Create(ctx, "/src/bakery", deshi.Options{Connection: "work", Model: "MODEL"})
// ...
err = chat.Send(ctx, deshi.Prompt{Text: "The login test fails, fix it"})
// ...
for event, err := range chat.Events(ctx, 0) {
	// deshi.Text, deshi.Reply, deshi.CommandResult, deshi.TurnEnded, ...
}
```

`Send` returns when deshi records the prompt. The turn continues in the
background. **Exit the loop on `deshi.TurnEnded`** to process a single
turn. Otherwise, `Events` waits for more events until the session closes
or the context ends.

In a function that returns an error, use this loop body to print each
reply and check the outcome.

```go
if err != nil {
	return err
}
switch body := event.Body.(type) {
case deshi.Reply:
	fmt.Println(body.Text)
case deshi.TurnEnded:
	if body.Error != nil {
		return body.Error
	}
	if body.How != "done" {
		return fmt.Errorf("turn ended with %s", body.How)
	}
	return nil
}
```

Call `harness.Close(ctx)` when your program finishes. It closes all open
chats and stops their commands and servers. The [CLI implementation](../cmd/deshi/prompt.go)
shows how to handle interruption and print only the last reply.

## Follow events

`chat.History(ctx)` returns the current history, including changes from
other programs. To follow new events, call `chat.Events(ctx, n+1)`, where
`n` is the highest event number in that history. Starting at zero also
replays events that a rewind removed from the current history.

A numbered event corresponds to a log record. Live events such as
`deshi.Text` have `N == 0`. A slow reader can miss these fragments.
Use `deshi.Reply` for the complete text. See the [event types](../event.go)
and their [fields and JSON names](../internal/engine/event.go).

- `deshi.RequestVoid` means an attempt produced no usable reply. Its
  `Again` field gives the next attempt time, or zero if no retry follows.
- `deshi.OptionsChanged` reports changes such as an API switch or a
  refusal of the requested effort. On a refusal, `Refused` holds the original
  choice and `Effort` the level that worked, or `""` for the server's default.
- `deshi.TurnEnded` gives the outcome in `How`. Only `"done"` indicates
  success.

### Separate model text from your UI

The harness owns what the model sees. Your program, as the host, owns
what the user sees. You shouldn't have to parse text formatted for the
model to find what to show.

`CommandResult.Text`, `Compacted.Text` and the blocks in `Input.Notes` are
what the model gets. Their form can change in any release, so don't show
or parse them. Use these fields instead:

| Field | Contents |
| --- | --- |
| `Input.Text` | The message itself, without the generated blocks. |
| `Call.Description` | Optional purpose of a shell script, supplied by the model. New chats offer the `description` argument. Existing chats retain their original tools. Show the command from `Call.Command` for inspection. Never run the description or use it to decide whether a command is safe. |
| `CommandResult.Written` | What the command or tool wrote, without its last line break. `nil` if it wrote nothing. |
| `CommandResult.Reason` | Why a call didn't run, broke off or was stopped, why some of its output is missing, or why the model didn't get an image. Empty if the user stopped it. |
| `CommandResult.Files` | Images and other files from a tool that the model got only by name. `Images` has the ones it can see. |
| `Compacted.Summary` | The model's whole summary. Empty for a plain compaction, which asks no model. |

`Written` usually has one part. If the output was too long, it has more,
with something left out between each two. Mark those gaps in your own way:

```go
shown := strings.Join(result.Written, "…")
```

The whole output is in the file that `CommandStarted.Output` names, or
`CommandResult.Output` if there was no `CommandStarted`. Take the status
from `How`, `Exit`, `Took`, `Left` and `Failed`.

These fields come from the log, so they are the same live and in the
history. They also work for chats from older versions, with some limits:

- A closing tag in an old summary can read `< /summary>`.
- In output that was shortened, text identical to deshi's own mark for that
  call counts as a gap.
- If a server refused the arguments of a call, `Written` also has the help on
  the tool that deshi put below the answer.
- A line of deshi's that the call may have written itself stays in `Written`.
  Examples are the line for an output that could not be read, if a crash cut
  the command off, and lines beside many bad UTF-8 bytes.

### Background commands

Use `deshi.CommandResult` and `deshi.CommandEnded` for your UI. When a
command exceeds `wait`, `CommandResult.How` is `"running"`. For the model,
the result ends with one `<job>` block giving the ID, PID, stop command and
output path. There is no second running notification. Use `chat.Running()`
and `chat.StopCommand(ctx, id)` to manage commands from the host.

When a command ends, deshi gives the model a block like this:

```text
<job id="c1" status="completed" exit="0" time="11:06:12.347" duration="5.023s">
$DESHI_CHAT/out/c1.txt
</job>
```

`time` is the local time when the shell exited. `duration` is elapsed
seconds, not time since handoff. Nonzero exits report `failed`. A stop
reports `stopped` with a reason. Recovery reports `unknown` if the end
wasn't observed, without inventing a time or exit code. Completions arrive
in log order and can start a turn. A user stop doesn't start one. A fork
reports inherited jobs as `elsewhere` and doesn't receive their completions.

## Control a turn

| Method | When to use it |
| --- | --- |
| `chat.Steer` | Send another message during a turn. If it returns `false, nil`, use `Send` to start a new turn. |
| `chat.Stop` | End the current turn. Earlier background commands can continue. |
| `chat.Continue` | Resume after a failure, stop, or truncated reply without adding a message. |
| `chat.Ask` | Ask a separate question about the chat. This runs no commands and adds no events or records. |

For a question that belongs to no chat, use [`harness.Complete`](#ask-without-a-chat).

To reopen a chat, pass its ID to `harness.Open`. After a crash, deshi
tries to stop leftover commands and records the outcome of the
interrupted turn. It [never repeats a call during recovery](adr/0002-record-before-execution.md).

Several programs can share a home directory. Only one can work in a
given chat at a time. A competing writer gets a `*deshi.BusyError`.
Within one harness, use the same session for concurrent callers.

## Ask without a chat

`harness.Complete` asks a model for one short text, such as a title. It
creates no chat and works with any connection, including a ChatGPT plan.

```go
ctx, cancel := context.WithTimeout(ctx, time.Minute)
defer cancel()
answer, err := harness.Complete(ctx, "work", "MODEL", "Give this text a title of six words or fewer.", text)
```

- The model gets the instructions, the text and the connection's own
  settings. It gets no system prompt, project instructions, skills, tools
  or chat history. Both texts are required.
- Deshi asks only the model and connection you name. It never falls back
  to another one. If the API is unknown, it can try the connection's other
  APIs, as in a chat.
- Deshi asks for the lowest effort the model is known to take, including
  `none` if it is listed. If no effort is known or the server refuses it,
  the server's default applies.
- A reply has at most 1,024 tokens, including reasoning, or fewer if the
  model or the user's setting allows less. ChatGPT plans don't take this
  limit. If another server refuses the field, deshi leaves it out. The
  limit never applies to chats.
- Deshi doesn't save or log the texts or the answer. It remembers refused
  settings, such as an effort, for later requests.
- `Answer.Usage` covers all attempts, also beside an error. `Accounting`
  and `Spending` don't include it.

A busy server is asked again as in a turn, which can take minutes, so set
a deadline. `harness.Close` ends the request with `ErrClosed`. A reply that
was refused, cut off or empty is a `*deshi.Error` of `KindNoAnswer`. A model
that always reasons at length can reach the limit, so choose a small one.
An error can repeat words of the request. Don't log it if they are private.

Requests name the app in the `X-Title` header, as `Deshi`. To use your own
app's name for one call, pass it last to `harness.CompleteWithTitle`:

```go
answer, err := harness.CompleteWithTitle(ctx, "work", "MODEL", instructions, text, "Bakery")
```

It otherwise works like `Complete`. Retries of the call keep the title. A
blank title means `Deshi`, and a title with a control character is an error.
If the [connection's headers](connections.md#request-headers) set or remove
`X-Title`, they win. Chats, model lists and other completions keep their own
title. The server can read it, so don't put anything private in it.

## Rewind or fork a chat

Pass the event number from `chat.History` to `chat.Rewind(ctx, at)`
between turns.

| Event | Result |
| --- | --- |
| `Input` | Return to just before the message. The returned prompt includes its text, ID, available images, and skill name. |
| `RequestStarted`, `Reply`, `CommandStarted`, `CommandResult`, or `CommandEnded` | Return to just after the reply and all its commands. |
| `Rewound` | Undo that rewind. |

A rewind leaves files and running commands alone. If commands ran in
the removed part, deshi tells the model with the next message. Read
`chat.History` again after a `deshi.Rewound` event.

`chat.Fork(ctx, at, folder)` creates an independent chat at the same
points, even during a turn. Use `at == 0` for all completed turns. Pass
an absolute path for a different working directory or `""` for the
current one. Running commands stay with the original chat.

The same log and connection settings produce identical request bytes.
Reopened chats and forks use the current connection settings. Changes to
`temperature`, the reasoning field, or a reply limit can change the
request. See [how deshi builds requests](adr/0001-chat-log.md).

## Shorten a chat

As a chat approaches its context limit, deshi asks the model to summarize
it. The next request continues from that summary. After a refusal, deshi
can retry with fewer old images and tool outputs. It removes the oldest
items first to save at least half the eligible bytes in each group.
If the server rejects images, deshi omits all old images. The log keeps
the originals.

Use `chat.Compact(ctx, hint, false)` to request a summary. The hint tells
the model what to keep. If the server keeps refusing requests, call
`chat.Compact(ctx, "", true)`. This sets `plain` to `true` and uses a list
of the user's messages as the summary. It requires no model or network
request.

### Let the model choose tool outputs to omit

`Config.PruneContext` supplies the initial setting to prompt templates only.
It does not enable the tool or change an existing chat's prompt.

To opt in, return `deshi.PruneContextTool()` from a host's
[`ToolServer.Tools`](#provide-tools). Deshi handles this tool itself.
Omit it to disable further calls and context warnings, including in an
open chat. This does not restore outputs omitted earlier.

While the host offers the tool and the model's context window is known,
Deshi checks estimated usage before each regular request, even within a
turn. At 70%, 85% and 95% of the automatic compaction threshold, Deshi
adds a `<context-usage>` note for the model. If usage crosses several
thresholds at once, only the highest applies. The model decides whether
to prune. Automatic compaction still applies.

The model calls `prune_context` with `{}` to list the oldest 100 eligible
results and see how many remain. It can select up to 100 distinct IDs per
call, for example `{"calls":["c1","c4"]}`, and repeat both steps in the
same turn. A batch with an ineligible or repeated ID changes nothing.

Only completed results the model has seen qualify. Deshi replaces tool
images and text that saves at least 4 KiB with file references. It keeps
exit status, tool calls, user messages and answers to questions.

A `deshi.Shrunk` event with `Why == deshi.ShrinkByModel` marks the change.
Each batch shortens the next request, except on the Messages API with
signed thinking. In that case, deshi queues each batch and skips queued
results in later lists. Deshi applies the batches together if the turn
succeeds and discards the queue if it does not.

Changing old input can invalidate cached tokens and earlier reasoning.
The next request may cost more. [Rewind](#rewind-or-fork-a-chat) to before
the change to restore the original context.

## Customize the system prompt

The harness runs the tool loop. The host decides how to present results,
when to request progress updates and what UI instructions the model needs.
By default the library and CLI use the same [short prompt](cli.md#system-prompt).
`Config.Prompt` replaces it with a trusted Go template. Returning `""`
omits it. `Config.System` appends your program's instructions as literal
text. Nonempty parts are separated by a blank line.

`Config.Instructions` can append a user's own instructions after that. It
receives the same `prompt.Data` as the first part. Use `prompt.Check` to
check a template before saving it, and `prompt.Render` to expand it here.
Use only trusted templates. Pass the error back to stop `Create` without
writing a chat. A chat and its forks keep the rendered text.

In new chats, deshi groups generated blocks in one `<context>` part,
with one newline between blocks. The user's images and text follow
outside it. `Prompt.Notes` adds host context in order. Each `Note.Kind`
names its block (`open file` becomes `<open_file>`). Deshi escapes
attribute values and breaks up closing tags inside the block.

The first visible message starts the context with `<environment>`,
independently of the system prompt. A fork keeps the original start date,
system and message layout. A directory change adds a `<cwd>` update
without editing the copied messages. Compaction starts with a full
`<environment>` block for the current directory.

To skip automatic [project instructions](cli.md#project-instructions),
return false from `Config.ProjectInstructions` for the chat directory.
Deshi checks before the first message and when it reloads files after a
move or compaction. The default is to read them. This setting does not
remove earlier messages, disable skills or restrict shell access.

## Inspect local images

`view_image` is a native tool in new sessions. Its `CommandStarted` has
`Tool` set to `view_image`, an empty `Server` and no process. The result
references a copy in the session, so replay never reads the source again.
The [CLI guide](cli.md#inspect-images) explains which files the model can read.

Set `Config.Fit` to validate and resize pictures before storing and sending
them. Without it, deshi checks the image header but does not decode the
pixels or resize the file. A read or fitting error produces a failed
`CommandResult` without copying the rejected file into the chat.

## Provide tools

Implement [`deshi.ToolServer`](../tool.go) to provide tools from your
program. The [shelf example](../example_test.go) uses
[`deshi.Tool` and `deshi.ToolResult`](../internal/engine/tool.go) to count
loaves.

```go
chat.Serve(shelf{}) // it has the methods Name, Tools and Call
```

`Serve` replaces the host's current list of servers. Call it again after
a fork or reopen. A host server takes precedence over a configured server
with the same name. Reserve host names with `Config.ServerNames`.

The first message lists server names in `<mcp_servers>`. Later messages
report changes and removals. Deshi calls `Tools` to detect changes, so
answer from memory. The model sees `about` only when it asks for the list
of tools. Put host instructions in the system prompt, not in `about`.

The model uses [one fixed tool](adr/0003-fixed-tools.md), `mcp`, to list,
inspect, and call server tools. A call produces `deshi.CommandStarted`
with the server and tool names, then `deshi.CommandResult`. A lookup
produces only the result. The chat directory holds the full output.
Use `Config.Fit` to resize images for the model.

`chat.Stop` stops waiting for a tool immediately. The server may still
complete the operation. Set `Tool.Asks` for a tool that waits for the
user. If the user sends a message with `chat.Steer`, deshi withdraws the
question. A message with a `Prompt.Cause` isn't the user's: it waits until they
have answered.

## Manage MCP servers

The harness also reads [user and project servers](mcp.md). By default,
chats can start project servers without confirmation. Set
`Config.ProjectServers` to decide which directories to trust. In that
callback, inspect `harness.ProjectMCPServers`. Calling `harness.MCPServers`
there would invoke the callback again.

| Task | Harness methods |
| --- | --- |
| List servers and their state without starting them | `MCPServers` |
| Connect to servers and check their tools | `CheckMCPServers` |
| Edit a user's servers | `SaveMCPServer`, `DeleteMCPServer`, `TurnMCPServer` |
| Replace a user's JSON entry | Read `MCPServer.Entry`, then call `SaveMCPEntry`. |
| Edit a shared `.mcp.json` | `SaveProjectMCPEntry`, `DeleteProjectMCPServer` |
| Enable or disable a project server for one user across worktrees | `TurnProjectMCPServer` |

`MCPState.Project` identifies project servers. If no project file exists,
`SaveProjectMCPEntry` creates one at the repository root or in the
specified directory outside a repository. Project entries use
milliseconds for `timeout`. Personal entries use seconds.

If a server reports a `*deshi.SignInError`, call `harness.SignIn`.
Its callback receives the URL to open in a browser. Pass the URL directly
to the browser. Never pass it through a shell. Use `harness.SignOut` to
end the login.

A `deshi.MCPServer` can contain secrets, including literal keys. Hide
these values in your interface. `Variables` lists the environment
variables that the entry references.

## Skills

Chats discover [skills](skills.md) automatically. `harness.Skills` lists
the skills and explains why some are unavailable. `harness.SkillPlaces`
lists the directories it checked. Offer slash commands only for entries
with `ForUser` set. `harness.TurnSkill` changes the user's preference
across directories. Open chats see the change with the next message.

Set `Prompt.Slash` to the words the user typed. Exclude any text your
program adds to `Prompt.Text`.

```go
err = chat.Send(ctx, deshi.Prompt{Text: quote + words, Slash: words}) // words: "/proof the rye page"
```

An empty `Slash` leaves the slash command as ordinary text. If the user
names a disabled or broken skill, `Send` and `Steer` return a
`*deshi.SkillError` without changing the chat. `deshi.Input.Skill`
identifies the skill that deshi loaded.

## Models and catalog

`harness.Models` reads [model details](connections.md) without a network
request. The source fields distinguish `FromUser`, `FromServer`,
`FromRefusal`, `FromCatalog`, and `FromNobody`. Label effort levels from
`FromOthers` as unconfirmed. Let users enter their own levels.
A nil `Efforts` slice means unknown. An empty, non-nil slice means the
model takes no effort setting.

`harness.Refresh` compares the new list with the usable models saved for
this connection and server address. It rejects the update if:

- The server lists no usable chat models.
- A saved model disappears and deshi detects a missing page, an entry
  without an ID, or an unreadable field for that model.
- A model loses known details and deshi cannot read one of its fields.
- A model loses known details and a request for extra details fails or
  omits that model. Deshi skips this check if the saved list shows that
  the main response supplied all the model's details.

In these cases, `Refresh` returns `nil` and a `*deshi.Error` of kind
`deshi.KindBroken`. The harness keeps the list and what it learned from
refusals. Call `harness.Models` to read the saved list.

A complete list with usable models can remove models or details.
For optional details, deshi treats HTTP 404, 405, 410 and 501 as signs
that the server does not support the endpoint.

`Refresh` can save an empty or partial list if no usable list exists for
this credential revision. `SaveConnection` changes the revision when you
change `KeyEnv` or `Headers`.

- With `KeyEnv` set, neither `SetKey` nor a change to the variable's value
  changes the revision. The connection uses the variable, not the stored key.
- With `KeyEnv` unset, `SetKey` changes the revision after a successful
  write unless the key matches a copy already in memory.
- Signing in to ChatGPT again keeps the same revision because the
  connection stays with one account.

The revision is an opaque value that contains no key material. Deshi
instances that share a home directory can detect changes through it.
The check normally needs no extra key store access. A revision change
can trigger one new read. Deshi may miss changes from older versions
or direct edits to the key store or connection file.

The library uses no public catalog by default. Set `Config.Catalog` to
`deshi.ModelsDev` or another catalog URL to enable it. Use
`Config.UseCatalog` to let users disable it at runtime.

- `harness.Refresh` requests the server's list and refreshes a missing
  catalog or one older than a day. After a catalog failure, the harness
  waits ten minutes before another attempt.
- Without a cached copy, `Refresh` waits up to three seconds for the
  catalog. A slower download continues in the background. Call
  `harness.Models` each time you show the list.
- `harness.RefreshCatalog` updates the catalog without contacting any
  model server.
- If the program exits after a refresh, call `harness.WaitForCatalog`
  before `harness.Close`. Closing the harness cancels an active download.

### Cache length

On Messages, the library asks for an hour when the model charges for
cache writes. Set `Config.Cache` to `deshi.CacheMinutes` if your program
sends one message and exits. `Connection.Cache` takes precedence. Only
set it on Responses or Chat Completions if the gateway also accepts
`cache_control`. See [prompt caching](connections.md#prompt-caching).

### Estimate API costs for other clients

`harness.CatalogEstimator()` reads the cached catalog without downloading
it. It returns `nil` if there is no copy or the catalog is disabled. Take
this snapshot outside any chat lock. The returned function is safe for
concurrent calls and does no I/O. It does not check `Config.UseCatalog`
again. Stop using it if the user opts out, and take a new snapshot after
a refresh to pick up changed rates.

```go
if estimate := harness.CatalogEstimator(); estimate != nil {
	if usd, ok := estimate(model, input, output, cacheRead, cacheWrite); ok {
		fmt.Printf("Estimated API cost: $%.6f\n", usd)
	}
}
```

Pass a bare model ID or `MAKER/MODEL`. As in `deshi.Usage`, input excludes
cache reads and writes, and output includes reasoning. The estimator uses
only [catalog API rates](connections.md#token-prices), not connection
settings or server reports. It prices all cache writes at the
five-minute rate. A zero estimate with `ok == true` means the
rates are zero. An unknown or ambiguous model, negative or all-zero
counts, or a missing rate for any token used gives `ok == false`.

## Sign in with ChatGPT

`harness.SignInChatGPT` lets a user's [ChatGPT plan](connections.md#use-a-chatgpt-plan)
replace an API key. It creates the connection if necessary and returns
when the user finishes in the browser. Then call `harness.Refresh` for
the models. Chats need no other changes.

```go
err := harness.SignInChatGPT(ctx, "chatgpt", openInBrowser) // func(address string) error
```

- The browser must run on the same machine as the harness. Cancel `ctx`
  to end the login early.
- Check for `ErrChatGPTDeclined` and `ErrChatGPTNoPlan`. With `ErrNotKept`,
  the login works only until the program ends.
- A failed login creates no connection, except with `ErrChatGPTNoPlan`.
  That connection remembers the account, so the user can try again. To use
  another account under the same name, delete the connection first.
- `harness.ChatGPT` returns the status without a network request.
  `harness.SignOutChatGPT` ends the login. `ErrChatGPTNotRevoked` means the
  user is signed out here but OpenAI did not confirm it.
- `Connection.Account` is `AccountChatGPT` for these connections. Show that
  the chat uses the plan and link to `ChatGPTUsage`.
- An error of `KindNoMoney` with the `Code`
  `subscription_sharing_usage_limit_exceeded` means a usage limit was reached,
  of the plan or of deshi alone. Don't tell the user that the plan is used up,
  or guess when the limit resets. `Message` has OpenAI's reason, if it gave
  one, and ends with `. See ` and `ChatGPTUsage`. `RequestID` and `RetryAfter`
  are set if OpenAI sent them. The harness does not retry.

## Test without a provider

Use the [`fake` package](../fake) for a scripted model server. Call
`fake.KeysInMemory(m)` in `TestMain` to keep tests away from the system
key store. Use `fake.LockKeys(t)` to simulate a key store that refuses
access until the test ends.

## Accounting and context

For a live meter, use `session.AccountingAt(ctx, last)` with the highest
record number from `History`, then count new events starting at `last+1`.
This preserves spending on rewound requests even as a new reply arrives.

`session.Snapshot(ctx)` reads a [context report](../internal/report/inspect.go)
and an [account](../internal/report/accounting.go) at the same record.
`session.Accounting(ctx)` groups requests by turn and connection. It counts
each attempt including failed retries, background turns and summaries.
A turn's `Title` is the start of its first message. In a context report it
is the start of a message, or the command or tool a result came from.
Rewinding keeps expenditure. Forking starts a new account after the copied
prefix. `Ask` and `Complete` return their own usage outside the chat. `h.Spending(ctx)` groups
all saved chats by folder and connection. Deleted logs no longer contribute.

Both reports count explicit `/name` loads and the tokens in their skill
notes. Reading a file with Bash counts only as Bash activity. Image reads
have their own `view_image` activity, including wait time, outside the
shell and MCP totals.
Catalogue and result tokens estimate text and images when first supplied,
without charging for them again on each turn.

Tools are grouped by server, name and operation. Lookups and rejected
attempts are separate from execution. Failures include nonzero exits and
stops. Repeats compare identical commands or compact JSON arguments within
each chat. Wait includes discovery and startup, excluding background time.
Older logs lack clipping and startup observations. The report omits
commands, argument values and results.

`session.Capabilities(ctx, at)` compares the current skill and server
inventory with the catalogue retained at that record. Zero means now.
The report includes built-in tool names, skill precedence, availability,
description detail, saved sign-in state and known tool schemas. Omitted
means a description is absent and would not fit now. Older notes may only
say listed. An absent entry may have been removed since that record.

This reads local files, saved sign-in status and the host's tool definitions.
It never starts or probes an MCP server. Cached lists can be stale.
`h.Capabilities(ctx, id)` works without a live chat and cannot see live
connections or host definitions. Treat paths and server-supplied content
as private. The report omits connection settings and full skill instructions.
A skill without a description uses its first line as usual.

Input, cache reads, cache writes and output are disjoint. Thinking, when
reported, is part of output. Divide cache reads by all three input counts
combined for the cache hit rate. `missing` counts attempts without usage.
`unpriced` includes those and attempts with no reported or estimated cost.
See [token prices](connections.md#token-prices). Model durations span
request to outcome. Shell and MCP durations count the foreground wait,
excluding later background work. Times need not sum to elapsed time.

`session.Inspect(ctx, at)` shows retained context at a record, or now for
zero. `h.Inspect(ctx, id, at)` and `h.Accounting(ctx, id)` also work on
closed chats. Compare a compaction at record N with N−1 to see the change.
This follows the request builder, including shortened results and rewinds.
It shows the text and source of each part, omitting raw provider payloads
and image bytes. Treat this text as private. It can contain credentials.

The total follows the compactor's estimate, using the last applicable
server count plus subsequent text and images. Categories divide that
total by text bytes, weighting each image like 3,000 tokens. They are
estimates. A zero window means there is no known automatic threshold.
