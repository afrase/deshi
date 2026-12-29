# 0005. Give each session one writer

**Status** Implemented (retrospective)

## Context

A reply, a command result, and a stop request can arrive together.
Two programs can also open the same chat. Concurrent writers could
assign the same record number twice. On restart, a program needs to
distinguish a crashed writer from one still at work.

## Decision

One [session goroutine](../../internal/engine/session.go) owns the turn and writes the
log. Workers handle requests and commands, then report results to the
owner. Goroutines recover from panics, including panics in host code.

Across programs, an exclusive [file lock](../../internal/log/lock.go)
protects each chat. The writer holds the lock while a turn runs, a
background command runs, or the writer still has a record to save.
The operating system releases the lock if the process exits.

## Consequences

Other programs can read the chat. A competing writer gets a
`*deshi.BusyError`. An idle session can stay open while another program
works in the same chat.

When a program acquires the lock, it [rereads the log](../../internal/engine/session_log.go)
before starting a turn. It can now repair an interrupted turn without
stopping another writer's work. A command that outlives a turn can
keep the chat busy until the command ends.

The [session implementation](https://github.com/afrase/deshi/commit/98bb6928a93a118f12c415fe9babf5a80d6e00f6)
and [file lock change](https://github.com/afrase/deshi/commit/9681738e88a18042231c599b38272dcc55fa1af1)
explain the two ownership rules. [Reader tests](../../internal/engine/live_test.go)
and [recovery tests](../../internal/engine/repair_test.go) cover access from another
program.
