# deshi

A small coding agent, as a Go library and a command. 弟子 (deshi) is Japanese for apprentice.

**Early work: nothing here is ready to use yet.**

What it is meant to be:

- **One tool, a shell command.** No edit, search, todo or plan tools. The system prompt is three lines.
- **Every chat is one file that only grows.** What the model is sent is built from that file and from nothing else, so a chat survives a crash, can go back to any earlier point, and can be forked.
- **Your own key and your own address.** Anthropic Messages, OpenAI Responses, and OpenAI Chat Completions for compatible servers.
- **Made to be embedded.** The library never touches the program's working folder, environment, signals or default logger.

macOS and Linux.

## License

MIT
