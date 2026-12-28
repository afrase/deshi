# Architecture decision records

These records explain the design choices behind deshi's
[project rules](../../AGENTS.md). Records 0001–0005 are retrospective.
They describe the implementation and link to the commits and tests
that document each decision.

| Record | Question |
| --- | --- |
| [0001 · Chat log](0001-chat-log.md) | How can deshi rebuild a request after a restart? |
| [0002 · Command and tool execution](0002-record-before-execution.md) | What if a process dies before it saves a result? |
| [0003 · Fixed tool definitions](0003-fixed-tools.md) | How can servers change while a chat runs? |
| [0004 · Model capabilities](0004-model-capabilities.md) | What if a server lists only model names? |
| [0005 · Session ownership](0005-session-ownership.md) | How can two programs share a chat directory safely? |
| [0006 · ChatGPT plan](0006-chatgpt-plan.md) | How can one vendor's login stay out of the core? |

## Add a record

Use the next number and a short filename. Describe the problem, the
decision, and its consequences. Include the status and link to relevant
code or tests. If a later decision replaces an earlier one, link the two
records and mark the earlier one as superseded.
