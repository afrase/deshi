# 0002. Record a command or tool call before it runs

**Status** Implemented (retrospective)

## Context

A program can crash after it starts a command but before it records the
process ID. The command can still change files. Similarly, a server can
complete a tool call just before its connection breaks. Repeating either
operation could apply the same change twice.

## Decision

The harness runs each requested call at most once. It writes the start
record and syncs it to disk before it allows the operation to proceed.

1. Start Bash behind a [gate](../../internal/shell/gate.go). The process
   waits for input from the harness.
2. [Record the command](../../internal/engine/command.go) with the process ID, start time,
   and output path.
3. Release the gate. If the harness dies first, the pipe closes and Bash
   exits without running the command.

For a [server tool](../../internal/engine/mcp.go), the harness records the server and
tool names before it calls the server.

## Consequences

[Recovery](../../internal/engine/repair.go) can distinguish an unstarted call from one
whose effects it cannot determine.

| Last evidence for a call | What recovery can conclude |
| --- | --- |
| The model requested the call. No start record exists. | The call did not run. |
| The start record exists without a result. | The outcome is unknown. The harness may have crashed before it released the gate. |
| The log contains a result. | Use the recorded result. |

Recovery tries to stop leftover processes and never retries a call.
When the outcome is unknown, check the files or the server before
requesting the operation again. A new request can cause the same
operation to run again.

The [gate change](https://github.com/afrase/deshi/commit/f3ad8b34513ae90df7f006746213bed46652ff8e)
describes the original crash window. [Crash tests](../../internal/engine/crash_test.go)
stop the harness on both sides of the write. [Server tests](../../internal/engine/mcp_server_test.go)
cover a lost connection and cancellation.
