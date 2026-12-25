# deshi

A small coding agent, as a Go library and a command. 弟子 (deshi) is Japanese for apprentice.

**Early work.** It can run a prompt from the terminal and as a library, with OpenAI's Responses API and Anthropic's Messages API. What isn't there yet: a chat in the terminal, with going back and forking there, and OpenAI's Chat Completions. The file format and the Go API may still change.

What it is meant to be:

- **One tool to work with, a shell command.** No edit, search, todo or plan tools. The system prompt is a few sentences. A second tool, `mcp`, reaches the tools that the program around it adds.
- **Every chat is one file that only grows.** What the model is sent is built from that file and from nothing else, so a chat survives a crash, can go back to any earlier point, and can be forked.
- **Your own key and your own address.** Anthropic Messages, OpenAI Responses, and OpenAI Chat Completions for compatible servers.
- **Made to be embedded.** The library never touches the program's working folder, environment, signals or default logger.

macOS and Linux.

## Try it

It needs Go 1.26 or newer, bash, and a key of your own.

```sh
go install github.com/afrase/deshi/cmd/deshi@latest
```

or, in a copy of this repository, `go build ./cmd/deshi`.

Add a connection. It asks for the key without showing it, keeps it in the system's key store (the keychain on macOS, the Secret Service on Linux), and asks the server for its models:

```sh
deshi connect add work --url ADDRESS
```

`ADDRESS` is what the provider's documentation gives, with or without `/v1` at its end. `--key-env VARIABLE` takes the key from a variable each time instead of storing it.

Then run a prompt in the current folder:

```sh
deshi -p "The login test fails, fix it" --model work/MODEL
```

A call without `--model` lists the models. The chat's id goes to stderr: `--resume ID` goes on in that chat. `--json` prints every event, one to a line. `deshi --help` has the rest.

Requests for a chat carry its id as `X-Session-Id`, by which gateways group what they record. The connection's `headers` in `connections.json` change that: a header of that name replaces it, and an empty value removes it. In a value `${NAME}` stands for a variable of the environment and `${DESHI_SESSION}` for the chat's id, for a gateway that wants another name:

```json
"headers": {"X-Session-Id": "", "X-Conversation": "${DESHI_SESSION}"}
```

A header with `${DESHI_SESSION}` is left out where no chat is involved, as when the server is asked for its models.

A server is asked for its models as clients of OpenAI's APIs do it, and as those of Anthropic's do if the first answer has gaps. If the size of a window or the levels of effort are still missing, it is also asked for `/v1/model/info` and `/model_group/info`, with the same key. LiteLLM's proxy has them there. A server that has none of these does no harm. Without a window a chat is only made shorter once the server has refused it. The connection's `limits` in `connections.json` come before all that a server says: `"limits": {"MODEL": {"window": 200000, "output": 32000}}`.

**Which API a model is asked over** is found without a request of its own. If you or the server's list say nothing of it, your message goes out over Responses. If the server refuses the API at once, the same message goes out over Messages, and what answered is remembered for the model. No other failure changes the API. A server may answer over an API and lose something on the way, such as the model's reasoning, and deshi gets no sign of that. Choose the API yourself then, for one model in `connections.json`, `"models": {"MODEL": {"api": "messages"}}`, or for all of a connection with `deshi connect add ... --api messages`.

**Which efforts a model takes** is known from three places only: the server's list, a refusal that names them, and what you wrote under `models` in `connections.json`: `"models": {"MODEL": {"efforts": ["low", "high"]}}`. deshi has no list of its own. `--effort` takes any word all the same. If the server refuses it the chat goes on without it and says so, and the levels that the server named are remembered. `"no_effort": true` says that a model takes none.

**The model's commands and tool calls run as you, without asking.** They can do what you can do. Use it in a folder you can restore.

Chats and connections are in `~/.deshi`, or in the folder that `DESHI_HOME` names. A chat's log holds all that was said and printed, secrets included.

## As a library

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

`chat.Steer` puts a message into the turn that runs, `chat.Stop` ends it, and `chat.Continue` goes on after one that failed or was cut off, without a new message. When the server is busy, a `deshi.RequestVoid` says when the next try starts.

The program can give a chat tools of its own, as a `deshi.ToolServer`: a name, a list of tools with their arguments, and a function that calls one.

```go
chat.Serve(shelf{}) // it has the methods Name, Tools and Call
```

A note with the next message names the servers and their tools, and later ones tell only what has changed, so servers may come, change and go in the middle of a chat. The model calls them all with the one tool `mcp`, which also lists a server's tools and explains one. A call has a `deshi.CommandStarted` with the server and the tool, and a `deshi.CommandResult`. A mere look at what there is has only the result. All of a result is in the chat's folder, and `Config.Fit` makes its pictures small enough for a server. A call is never made twice, and it ends at once with `chat.Stop`. A tool with `Asks` puts a question to the user, and a `chat.Steer` takes that back. Servers of the Model Context Protocol are not there yet.

`Config.System` adds what the program has to say to the system prompt of each new chat. `Config.Prompt` replaces the prompt itself: `deshi.DefaultPrompt()` gives the text to show and to change, with `{folder}`, `{system}` and `{date}` where a chat's own facts go. A chat keeps the text it began with.

A chat that gets too full is made shorter by itself: the model writes a summary and goes on from that. Of a request that the server refuses, half of the old images and outputs are taken out before it is tried again, or all old images if the server says that it takes none. `chat.Compact` asks for a summary at any time, with a hint of what to keep. Called with `plain` it asks nobody and sends nothing, so it gets a chat going again whatever the server refuses. The log keeps everything.

`chat.Rewind` goes back to an earlier event: to before a message, whose text and images it returns, or to after a step with all its commands. Called with the `deshi.Rewound` event it undoes that. Files are not changed back and commands go on running, and the model is told so. After a `deshi.Rewound`, read `chat.History` again: it has the chat as it stands, while `chat.Events` has all that ever happened. `chat.Fork` makes a second chat from the same points, in another folder if you like, also while a turn runs. `chat.Ask` puts one question on top of the chat and leaves no trace in it.

`harness.Close` ends what runs. After a crash, opening the chat again ends what was left running and writes down where the turn stopped. No command and no call to a tool is ever run twice. Several programs may use the same folder of chats, but only one at a time works in a chat: the others get a `*deshi.BusyError`.

The package `fake` is a model server for tests.

## License

MIT
