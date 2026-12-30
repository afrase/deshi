# 0001. Build each chat from its log

**Status** Implemented (retrospective)

## Context

A chat can outlive the program that started it. After a restart, project
instructions may differ and a tool server may no longer exist. Reading
those sources again to reconstruct past messages would change what the
model saw.

## Decision

Keep one append-only log per chat. Record the system prompt and tool
definitions when the chat starts. Record each message, note, reply, and
tool result as the chat progresses.

[The view package](../../internal/view/view.go) builds the conversation
from the log. [The API adapters](../../internal/api) encode it for the
selected server. Given the same log and connection settings, deshi
produces the same request bytes.

Format 4 records the original system and start date separately from the
prompt. Deshi builds the environment block from that record and the
folder changes on the current path. Older writers would omit this block
and render instruction files differently, so they may only read new
logs. Chats without the separate environment, including their forks,
keep the old file wrappers.

Format 5 groups the environment, notes and instruction files in one
`<context>` part before the user's message. The log still stores each
note separately. A fork records the original chat's format in `first.v`
so that it reproduces the same message boundaries. A missing `first.v`
means the fork predates grouping. Earlier programs can read format 5
but cannot continue the chat.

Only these operations change which earlier content the model sees.
Each adds a record to the log.

- Compaction replaces earlier messages with a summary.
- Halving reduces the size of old images and tool outputs in the request
  by omitting the oldest items first.
- With [host permission](../library.md#let-the-model-choose-tool-outputs-to-omit),
  the model can select completed tool outputs. This uses the same shrink
  record and file references as halving. The log keeps the originals.
- Rewind returns the conversation to an earlier event.

## Consequences

A rewind changes the conversation, but files and running processes
keep their state. A host can reconstruct the current chat with `History`
or read the full sequence with `Events`.

The log grows even when a summary shortens the conversation. It keeps
references to images and output files. A copy of the log alone cannot
restore those files. Connection settings can also change independently
of the log.

The [original view implementation](https://github.com/afrase/deshi/commit/8bdb1ec60f53b3ece7686e97d221bcb672890670)
separates the conversation from the API format. The [view tests](../../internal/view/view_test.go)
check how records affect the conversation. The [Responses tests](../../internal/api/responses/build_test.go)
compare encoded requests byte for byte.
