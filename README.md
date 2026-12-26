# deshi

A small coding agent, as a Go library and a command. 弟子 (deshi) is Japanese for apprentice.

**Early work.** It can run a prompt from the terminal and as a library, with OpenAI's Responses API, Anthropic's Messages API and OpenAI's Chat Completions, which most compatible servers speak. What isn't there yet: a chat in the terminal, with going back and forking there. The file format and the Go API may still change.

What it is meant to be:

- **One tool to work with, a shell command.** No edit, search, todo or plan tools. The system prompt is a few sentences. A second tool, `mcp`, reaches the tools of your MCP servers and those that the program around it adds.
- **Every chat is one file that only grows.** The log supplies the messages and tools. A chat survives a crash, can go back to an earlier point, and can be forked.
- **Your own key and your own address.** OpenAI Responses, Anthropic Messages, and OpenAI Chat Completions for compatible servers.
- **Nothing about a model is written in the code.** What it can do comes from its server, from you, or from a public list that is fetched and can be turned off.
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

`deshi models` lists the models, with the API that each is asked over, the efforts and the window that are known, and who said so. The chat's id goes to stderr: `--resume ID` goes on in that chat. `--json` prints every event, one to a line. `deshi --help` has the rest.

Requests for a chat carry its id as `X-Session-Id`, by which gateways group what they record. The connection's `headers` in `connections.json` change that: a header of that name replaces it, and an empty value removes it. In a value `${NAME}` stands for a variable of the environment and `${DESHI_SESSION}` for the chat's id, for a gateway that wants another name:

```json
"headers": {"X-Session-Id": "", "X-Conversation": "${DESHI_SESSION}"}
```

A header with `${DESHI_SESSION}` is left out where no chat is involved, as when the server is asked for its models.

A server is asked for its models as clients of OpenAI's APIs do it, and as those of Anthropic's do if the first answer has gaps. If the size of a window or the levels of effort are still missing, it is also asked for `/v1/model/info` and `/model_group/info`, with the same key. LiteLLM's proxy has them there. A server that has none of these does no harm. Without a window a chat is only made shorter once the server has refused it. The connection's `limits` in `connections.json` come before all that a server says: `"limits": {"MODEL": {"window": 200000, "output": 32000}}`.

**What the server leaves out comes from a public list.** Many servers list only names. [models.dev](https://models.dev) has the efforts, the sizes and the APIs of most models, so the command uses it after you and the server: whatever you wrote, the server lists or a refusal has shown comes first.

- `https://models.dev/api.json` is fetched when `deshi connect add` asks the server for its models, and only if the copy in deshi's folder is missing or over a day old. The command waits for it, 30 seconds at most, and says so if it takes long. It is never fetched for a chat or for `deshi models`.
- The request says nothing of you, your connections or your models. It has no key and no cookie, its `User-Agent` is `deshi`, and it says which copy is there already. As with any request, the site sees your IP address.
- `DESHI_CATALOG=off` turns it off: nothing is fetched, and a copy that is there isn't used. `DESHI_CATALOG=URL` names another list of the same form, which has a copy of its own.
- If it can't be fetched the command says so, the old copy stays, and nothing else changes.

A model gets the entry of the provider at the connection's address, or else that of its maker, who stands in front of the id (`MAKER/MODEL`) or is named by the list. Dots and dashes count as the same. If that gives no single entry, the list says nothing of the model.

**Which API a model is asked over** is found without a request of its own. If neither you nor the server's list says anything of it, your message goes out first over the API that the public list has for the model, or over Responses if it has none. If the server refuses the API at once, the same message goes out over the next one: Responses, Messages, Chat Completions. If the server lists several, the public list decides between Responses and Messages, and Chat Completions comes last. What answered is remembered for the model, and comes before the public list from then on. No other failure changes the API. A server may answer over an API and lose something on the way, such as the model's reasoning, and deshi gets no sign of that. Choose the API yourself then, for one model or for all of a connection:

```sh
deshi connect model work/MODEL --api chat    # or responses, messages, and auto to find it out again
deshi connect add work --url ADDRESS --api chat
```

What is chosen for the connection stays when you change its address or its key, until `--api auto`.

A chat goes on when its model or its API changes, in any direction. Only the reasoning stays behind, since no API can use that of another. It is still in the log, and is sent again if the chat comes back.

**Over Chat Completions** there is no standard field for reasoning. deshi sends back each field that the model's reply had, under the same name. If a server refuses that, the fields are left out from then on. `"reasoning"` in the connection's entry in `connections.json` names another field for it, or `"none"`. A standard message field such as `content`, `role` or `tool_calls` cannot be used for reasoning. Results are only text there, so pictures of a call follow in a message of their own.

**How long a reply may be** has to be said only over Messages. If neither the server nor you say it, deshi asks for up to 32,000 tokens. If the server refuses that as too many, it goes on with the number that the server names, or with half, and remembers it. A number that only deshi has come up with is not shown as the model's limit, and a reply that is cut there lets the next one be twice as long. If the server says that the chat and the reply don't fit together, a shorter reply is asked for before anything is taken out of the chat. What you wrote under `limits` stays as it is.

**Which efforts a model takes** is known from four places only: the server's list, a refusal that names them, the public list, and what you wrote under `models` in `connections.json`: `"models": {"MODEL": {"efforts": ["low", "high"]}}`. deshi has no list of its own. Where none of them knows a model, `deshi models` shows the efforts that at least half of the models in the public list take, and says that nobody has confirmed them. `--effort` takes any word all the same, and so should a program with a menu of them. If the server refuses it the chat goes on without it and says so, and the levels that the server named are remembered. `"no_effort": true` says that a model takes none.

**The model's commands and tool calls run as you, without asking.** They can do what you can do. Use it in a folder you can restore.

Chats and connections are in `~/.deshi`, or in the folder that `DESHI_HOME` names. A chat's log holds all that was said and printed, secrets included.

## MCP servers

A chat can use the tools of servers that speak the [Model Context Protocol](https://modelcontextprotocol.io). Yours are in `~/.deshi/mcp.json`:

```json
{
  "mcpServers": {
    "garden": {"command": "garden-server", "args": ["--read-only"], "env": {"GARDEN_KEY": "${GARDEN_KEY}"}},
    "bakery": {"url": "https://bakery.example/mcp", "headers": {"Authorization": "Bearer ${BAKERY_KEY}"}}
  }
}
```

A server has a `command` that is started here, or a `url`. `${NAME}` stands for a variable of the environment, and `${NAME:-WORD}` for WORD if there is none, so keys need not be in the file. `"enabled": false` turns a server off. `"timeout"` is how many seconds a call may go without a sign of life, 300 if nothing is said.

A project's servers are in the nearest `.mcp.json` from the chat's folder up to the top of its repository, in the form that other agents use, where the timeout is in milliseconds. They run in the folder of that file, and `${CLAUDE_PROJECT_DIR}` in it stands for the same folder. A project's server takes the place of yours with the same name. To turn one off for yourself, name it in your own `mcp.json` under the folder of the project's file: `"projectServers": {"/home/ida/garden": {"pond": false}}`, beside `"mcpServers"`. For a worktree that is the folder in the main one. **The command starts what a project's file names, without asking**, just as it runs the model's commands.

```sh
deshi mcp list             # what a chat in this folder can use; starts nothing
deshi mcp check [NAME]     # starts them, and says how many tools each has or what is wrong
deshi mcp login NAME       # signs you in to a server that wants it, in the browser
deshi mcp logout NAME      # forgets that, and tells the server
```

- A server starts when the model first looks at it or calls it. Each chat has its own. It ends when the chat is closed, when its entry changes, and 30 minutes after its last use. The model is told when what the server held for it is gone.
- The model hears of a server's tools with the next message once a chat or `deshi mcp check` has reached it, and until then only of its name.
- A change of the files counts from the next message on, in chats that are open too.
- A server that wants a sign-in says so in the call and in the check. No browser opens by itself. After `deshi mcp login` it works with the next call, in chats that are open too.
- A sign-in is kept in the system's key store, for the address that the server has now: with another address you sign in again. It is renewed by itself. Without a key store it can't be kept, so it ends with the command.
- A header `Authorization` in a server's entry comes before a sign-in, and there is none for that server then.

Most servers need nothing in the file for a sign-in. For one that registers no programs by itself, register one there with `http://localhost:8765/callback` as the address to come back to, and put it into the entry. The names are those that other agents use:

```json
"mill": {"url": "https://mill.example/mcp", "oauth": {"clientId": "CLIENT", "clientSecret": "${MILL_SECRET}", "callbackPort": 8765}}
```

`"scopes"`, with spaces between them, names what to ask for in place of what the server says, and `"authServerMetadataUrl"` where its authorization server describes itself.

## Skills

A skill is a folder with instructions for a certain task, in the format of [agentskills.io](https://agentskills.io). Its file `SKILL.md` says in the front matter what it is for:

```markdown
---
name: proof
description: Checks a recipe page for wrong amounts. Use before a page is published.
---

1. Weigh the flour ...
```

The model gets the name, the description and the folder of each skill with the first message, and reads the file when a step of its work calls for it. A prompt that begins with the name gives it the text at once:

```sh
deshi -p "/proof the rye page" --model work/MODEL
deshi skills               # what there is for this folder, and what can't be used and why
deshi skills off proof     # turns every skill of that name off for you, in all folders
deshi skills on proof
```

deshi looks in `.agents/skills` and `.claude/skills`, in the chat's folder and in each one above it up to the top of its repository, and then in the same two in your home folder. Of two skills with one name the first counts. If the top of a worktree has no such folder, that of the main worktree stands in. There is no folder for deshi alone.

- A skill that comes, changes or goes is told with the next message, in chats that are open too. When a chat has been made shorter, the model gets the whole list again and is told to read a skill again before it goes on by it.
- The list takes 16 KB at most, and less for a model with a small window. If there are too many skills, descriptions are cut first, then some skills have only their names, and then some are left out. The nearest folder is cut last. `deshi skills` says which ones a model with a large window gets by name only or not at all. One with a small window may get fewer. `/proof` works all the same.
- `disable-model-invocation: true` in the front matter keeps a skill from the model until you name it, and `user-invocable: false` keeps it from you. `when_to_use` is added to the description. Other fields, such as `allowed-tools`, do nothing.
- Nothing in a skill runs by itself, and its text goes to the model as it stands. If it has `${CLAUDE_SKILL_DIR}`, `$ARGUMENTS` or a command to fill in, the model is told what that stands for.
- What you turn off is in `~/.deshi/skills.json`. No skill's file is changed.

**A project's skills count without asking**, as its `AGENTS.md` does. The model may do what they say.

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

Rebuilding a request from the same log and the same connection gives the same bytes. A reopened chat or a fork uses the current connection settings. Changing an extra field such as `temperature`, the reasoning field or an output limit can change the request. The log keeps the chat's tools and messages. It stores no copy of the connection settings as a whole.

`chat.Steer` puts a message into the turn that runs, `chat.Stop` ends it, and `chat.Continue` goes on after one that failed or was cut off, without a new message. When the server is busy, a `deshi.RequestVoid` says when the next try starts.

The program can give a chat tools of its own, as a `deshi.ToolServer`: a name, a list of tools with their arguments, and a function that calls one.

```go
chat.Serve(shelf{}) // it has the methods Name, Tools and Call
```

A note with the next message names the servers and their tools, and later ones tell only what has changed, so servers may come, change and go in the middle of a chat. The model calls them all with the one tool `mcp`, which also lists a server's tools and explains one. A call has a `deshi.CommandStarted` with the server and the tool, and a `deshi.CommandResult`. A mere look at what there is has only the result. All of a result is in the chat's folder, and `Config.Fit` makes its pictures small enough for a server. A call is never made twice, and it ends at once with `chat.Stop`. A tool with `Asks` puts a question to the user, and a `chat.Steer` takes that back.

The user's MCP servers are there without any of that. `harness.MCPServers` lists those for a folder with their state, `SaveMCPServer`, `DeleteMCPServer` and `TurnMCPServer` change the user's file, for a page that lets the user edit JSON `MCPServer.Entry` and `SaveMCPEntry` give and take an entry as it is written, and `CheckMCPServers` reaches them and says what is wrong. If that is a `*deshi.SignInError`, `harness.SignIn` has the user sign in: it gives your function the address to open in the browser and returns when the user is done, and `SignOut` takes that back. Pass the address on as it is and never through a shell. A `deshi.MCPServer` has its values as they are in the file, keys included, so hide them where you show them. `Variables` names what it takes from the environment.

For the `.mcp.json` of a project there are `SaveProjectMCPEntry` and `DeleteProjectMCPServer`, which change the file that counts for a folder or make one at the top of its repository. Other agents read it too, so the timeout in an entry is in milliseconds there. `TurnProjectMCPServer` turns one of its servers on or off for the user alone: that is in the user's own file, holds in all worktrees of the repository, and never gets into the project's. `MCPState.Project` tells these servers from the user's own. `Config.ProjectServers` says whether the `.mcp.json` of a folder counts: without it, always. It can call `harness.ProjectMCPServers` to see what is in there. A server that you serve comes before one of the user's with the same name, and `Config.ServerNames` keeps your names from being saved for others.

Chats find the user's skills and those of the project by themselves. `harness.Skills` lists all for a folder, also those that can't be used and why, and `harness.SkillPlaces` says where it looked. The commands to offer for a chat are those where `ForUser` is true. `harness.TurnSkill` turns a name on or off for the user, which open chats have from their next message on. For `/name`, `Prompt.Slash` says which part of the text the user typed:

```go
err = chat.Send(ctx, deshi.Prompt{Text: quote + words, Slash: words}) // words: "/proof the rye page"
```

Without it a slash is only text. If the skill is off or broken, `Send` and `Steer` give a `*deshi.SkillError` and the chat doesn't change. The `deshi.Input` says in `Skill` which one was loaded.

`Config.System` adds what the program has to say to the system prompt of each new chat. `Config.Prompt` replaces the prompt itself: `deshi.DefaultPrompt()` gives the text to show and to change, with `{folder}`, `{system}` and `{date}` where a chat's own facts go. A chat keeps the text it began with. On the command line `deshi prompt` prints the text and `--prompt FILE` uses another.

`harness.Models` gives what is known of each model, without a request: its size, its efforts, the API it will be asked over, and who said so (`FromUser`, `FromServer`, `FromRefusal`, `FromCatalog`, or `FromNobody`). Efforts that are `FromOthers` are only what most models take, so show them as not confirmed. `Efforts` that are nil are unknown, and empty ones mean that the model takes none. When a turn has shown something new, as another API or an effort that is refused, a `deshi.OptionsChanged` says so.

`Config.Catalog` is the address of the public list, as `deshi.ModelsDev`. A library uses none unless you set it. `harness.Refresh` fetches it beside the server's list if the copy is over a day old, and after a failure not again for ten minutes. Only without any copy does it wait for the list, three seconds at most. If it takes longer it comes in the background, so call `harness.Models` each time you show the models. `harness.RefreshCatalog` fetches it in the same way without asking a server for its models, for connections that are there already. `Config.UseCatalog` lets the user turn it off while the program runs. A program that ends right after a `Refresh` calls `harness.WaitForCatalog` first, since `Close` gives up a request that still runs.

A chat that gets too full is made shorter by itself: the model writes a summary and goes on from that. Of a request that the server refuses, half of the old images and outputs are taken out before it is tried again, or all old images if the server says that it takes none. `chat.Compact` asks for a summary at any time, with a hint of what to keep. Called with `plain` it asks nobody and sends nothing, so it gets a chat going again whatever the server refuses. The log keeps everything.

`chat.Rewind` goes back to an earlier event: to before a message, whose text, images and skill it returns, or to after a step with all its commands. Called with the `deshi.Rewound` event it undoes that. Files are not changed back and commands go on running, and the model is told so. After a `deshi.Rewound`, read `chat.History` again: it has the chat as it stands, while `chat.Events` has all that ever happened. `chat.Fork` makes a second chat from the same points, in another folder if you like, also while a turn runs. `chat.Ask` puts one question on top of the chat and leaves no trace in it.

`harness.Close` ends what runs. After a crash, opening the chat again ends what was left running and writes down where the turn stopped. No command and no call to a tool is ever run twice. Several programs may use the same folder of chats, but only one at a time works in a chat: the others get a `*deshi.BusyError`.

The package `fake` is a model server for tests. Call `fake.KeysInMemory` in `TestMain`, so that your tests never touch the key store of whoever runs them. `fake.LockKeys` has it refuse every key until a test ends.

## License

MIT
