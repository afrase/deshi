# 0003. Keep tool definitions fixed for the life of a chat

**Status** Implemented (retrospective)

## Context

A host can add a tool during a chat. A server can disconnect or change
its tools. Editing the tool definitions in earlier requests can invalidate
the model's prior reasoning.

## Decision

Store the [tool definitions](../../internal/engine/prompt.go) in the first record of the
chat. New chats start with `bash`, `mcp` and `view_image`. The model uses `bash` for
shell commands, including searches and edits. All server tools share
the same `mcp` interface.

| Arguments to `mcp` | Action |
| --- | --- |
| `server` | List tool names and up to 160 characters of each first description line. |
| `server`, `tool` | Describe the tool and its arguments. |
| `server`, `tool`, `arguments` | Call the tool. Use `{}` for a tool that takes no arguments. |

[Notes](../../internal/engine/tool_notes.go) list servers by name. Even a
short task used to pay for every cached tool description and signature.
Now the model requests that information when it needs it. Only a host can
supply a short hint alongside its name, for example the issue for the chat.
The log still records a fingerprint of each catalogue so the next message
can flag a change without sending the catalogue.

## Local images (format 3)

Bash returns text. A model needs the pixels of a screenshot even when
there is no host or MCP server. The native [image reader](../../internal/engine/view_image.go)
uses the same start record, cancellation, image storage and replay as
server tools. It has no server or process. It never interprets command
output as an instruction to send a file.

New logs use format 3 so an older program can read but not run them:
it would mistake the new tool for a shell command. Existing chats and
forks keep their original tool definitions.

## Consequences

A chat can use a new server as soon as it learns about it. The model
may need an extra lookup before a call. Omitting
`arguments` only requests a description, even for a tool with no inputs.

A chat that began without `mcp` keeps its original tools when it reopens.
To use server tools in that case, start a new chat.

The [host tool interface](https://github.com/afrase/deshi/commit/aa4b4e4e3bf1d38611c78dd673c0dedc10bad5a5)
and [server notes](https://github.com/afrase/deshi/commit/1e15168fd2d414a6289b2471d8450a5b8824e932)
introduced this design. The [server note tests](../../internal/engine/tool_notes_test.go)
cover changes during a chat and after compaction.
