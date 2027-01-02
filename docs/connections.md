# Connections and models

A connection has a name, a server URL, and settings for its models.
In `work/MODEL`, `work` names the connection. Everything after the first
slash is the model ID, including any other slashes.

## Add or update a connection

Use your provider's base URL for `ADDRESS`, with or without a final `/v1`.
To disable the [public catalog](#public-catalog), set `DESHI_CATALOG=off`
before you add the connection.

```sh
deshi connect add work --url ADDRESS
```

deshi hides the key as you type. It saves the key in Keychain on macOS
or Secret Service on Linux. Press Enter at an empty prompt to keep the
stored key or connect without one if the server allows it.

To read the key from an environment variable each time, pass the variable
name to `--key-env`. Supply only the name on the command line.

```sh
deshi connect add work --url ADDRESS --key-env VARIABLE
```

Repeat `connect add` with the same name to update the URL or key and
refresh the model list. If you change the scheme, host, or port, the CLI
removes custom headers. It never sends the stored key to the new server.

For other settings, edit the connection's entry in the `connections`
array in `~/.deshi/connections.json` or `$DESHI_HOME/connections.json`.

## Use a ChatGPT plan

With a ChatGPT Plus or Pro plan you can sign in instead of using an API key.
OpenAI offers this as a preview.

```sh
deshi chatgpt login
deshi models chatgpt
deshi -p "The login test fails, fix it" --model chatgpt/MODEL
```

The browser must run on the same machine and return within five minutes.
Login creates a connection named `chatgpt`. For a second account, pass
another name to `login`. A connection stays with its first account.

deshi stores the login in the system key store and renews it automatically.
Without a key store, login fails. OpenAI ends a login that goes unused for
30 days. `~/.deshi/chatgpt.json` holds the account's email address and IDs,
but no tokens.

- `deshi chatgpt status` shows who is signed in, without a network request.
- `deshi chatgpt logout` removes the login and revokes it at OpenAI.
- At a usage limit, the turn fails with OpenAI's reason, if it gives one, and a
  link to [your usage settings](https://chatgpt.com/settings/usage). It can be a
  limit of the plan or one for deshi alone, so it can come while the plan has
  plenty left. deshi does not retry by itself.

The list contains the models your plan offers. The connection has a fixed
URL and API and takes no key. A connection with a key cannot become one
with a login, or the reverse. deshi counts tokens and, when prices are
available, [estimates what the same usage would cost over the API](#token-prices).
This estimate is not a charge against your plan.

## List models

```sh
deshi models
deshi models work
```

The first command lists models for all connections. The second limits
the list to `work`. Both read local data. Each entry shows the API,
reasoning efforts, and context window, with the source of each value.

During `connect add`, deshi requests the server's model list in the
OpenAI format. If details are missing, it also tries the Anthropic format.
For missing window sizes or effort levels, deshi checks `/v1/model/info`
and `/model_group/info` with the same key. LiteLLM proxies can supply
these details. Servers can omit both endpoints.

If a refresh fails, deshi reports the error but keeps the connection.
You can still specify a model ID from your provider.

If the server lists no usable chat models, deshi keeps the previous
usable list for this connection and address. It also keeps that list
when it detects an incomplete reply that would remove models or known
details. A complete list can contain fewer models. Run `deshi models`
to see the saved list.

To reuse the stored key, press Enter at the empty key prompt. If you
retype it, deshi treats it as new unless it already has a copy in memory.
After a new key or a change to `--key-env`, deshi can save an empty or
partial list.

While `--key-env` supplies the key, updating the stored key does not reset
the [refresh checks](library.md#models-and-catalog). Changing only the
variable's value or signing in to ChatGPT again also leaves them in place.
Deshi may miss credential changes that older versions make.

## Choose an API

deshi uses your first prompt to determine which API works. It sends no
separate test prompt. If the server refuses that API immediately, deshi
tries the same message over the next API. Other errors do not trigger a
switch.

- With no other information, deshi tries OpenAI Responses, Anthropic
  Messages, then OpenAI Chat Completions.
- The server's list takes priority over the public catalog. If the server
  lists several APIs, the catalog can break a tie between Responses and
  Messages. Chat Completions comes last among the listed APIs.
- If the server lists no APIs, deshi starts with the catalog's choice
  when available. After a refusal, deshi remembers which API worked and
  prefers it to the catalog's choice.

A server can accept a request but silently discard reasoning. If that
happens, select the API explicitly. The first command sets it for one
model. The second sets it for the connection.

```sh
deshi connect model work/MODEL --api chat    # or responses, messages, and auto to find it out again
deshi connect add work --url ADDRESS --api chat
```

A model's setting takes precedence over the connection's setting. An
explicit choice disables automatic fallback at that level. Changing the
connection's URL or key preserves your choice. Use `--api auto` at the
same level to clear it.

You can change models or APIs during a chat. The chat keeps the messages,
tool calls, and results. Earlier reasoning stays in the log. deshi can send
it again when you return to the original server, model, and API.

### Chat Completions

Chat Completions has no standard field for reasoning. By default, deshi
returns each reasoning field under its original name. If the server
rejects these fields, deshi omits them from subsequent requests.

Set `"reasoning"` in the connection entry to a custom field name or
`"none"` to omit reasoning. You cannot use standard message fields such
as `content`, `role`, or `tool_calls` for reasoning. Tool results carry
only text, so deshi sends images in a separate message.

## Context and reply limits

Set `limits` for a model in the connection entry.
For example, add `"limits": {"MODEL": {"window": 200000, "output": 32000}}`.
Both values count tokens. Your limits take precedence over the server's
limits and the catalog.

If the context window is unknown, deshi waits for a refusal before it
shortens the chat. When the chat and reply exceed the window together,
deshi requests a shorter reply first.

Only the Messages API requires a reply limit. If no source supplies one,
deshi starts at 32,000 tokens. If the server rejects that size, deshi
uses the limit in the error message. If the error gives no limit, deshi
halves the requested number of tokens. It remembers the result without
changing your settings.

deshi does not present an estimate as a model limit. If the model reaches
an estimated limit, deshi can double it for the next reply.

## Reasoning effort

Use `--effort` with a prompt to request a level. You can enter any single
word, even if `deshi models` omits it. If the server rejects the level,
deshi tries lower levels in descending order. It uses the levels in the
error, or the model's known choices if the error lists none. The chat
keeps the first level that works and tells you which one it used.

If no lower level works or the server rejects the field itself, deshi
omits the field and uses the server's default. It never selects `none`
on your behalf.

deshi uses levels from the server's list, its refusals, and the public
catalog. To add levels yourself, include
`"models": {"MODEL": {"efforts": ["low", "high"]}}` in the connection
entry. For a model that accepts no effort setting, use `"no_effort": true`
in place of `"efforts"`.

When no source specifies levels for a model, `deshi models` may show
unconfirmed suggestions. To select them, deshi considers catalog entries
that list effort levels. It suggests each level that appears in at least
half of those entries.

## Prompt caching

`cache_control` is a Messages API field. On Responses and Chat
Completions, deshi sends `prompt_cache_key` but omits `cache_control`
by default. A model's cache prices do not tell you whether the gateway
accepts that field.

On Messages, deshi asks for an hour of caching if it finds a positive
price for cache writes in your settings, the server's list or the public
catalog. Otherwise it asks for the server's default, usually five minutes.
An hour costs more to write but can save money if you return to a chat
later. `deshi -p` uses the shorter duration by default.

If your gateway accepts `cache_control` on Responses or Chat Completions,
you can opt in for that connection. The same option sets the duration
on Messages:

```sh
deshi connect add work --url ADDRESS --cache 1h    # or 5m; auto restores the defaults
```

On Responses and Chat Completions, a known read price without a positive
write price indicates automatic caching. In that case deshi omits the field
even with `5m` or `1h`. If the server rejects an hour, deshi falls back to
the server's default for that model.

## Fields a server rejects

deshi adds some optional fields, such as `cache_control`, its `ttl` and
`prompt_cache_key`. If the server rejects a field by name, deshi omits
it from then on.

If the server returns an error such as `400` without naming the field,
deshi omits one field at a time until the request works. If the error
mentions an unknown field, deshi remembers the last one it omitted for
that model. Otherwise it forgets the result when the program ends.

`deshi connect add` clears what deshi remembers about refusals only
when the model list refresh succeeds.

## Request headers

Requests to a model server identify the app with `X-Title: Deshi` and
`User-Agent: deshi`. Chat requests also include the chat ID in
`X-Session-Id`. deshi never puts chat text or a folder name in the app
title. Only a program that uses the library can change the default, for a
single call of
[`harness.CompleteWithTitle`](library.md#ask-without-a-chat).

A header in the connection entry replaces a default header of the same
name. An empty value removes it. These settings omit the app title and
send the ID as `X-Conversation`.

```json
{
  "headers": {"X-Title": "", "X-Session-Id": "", "X-Conversation": "${DESHI_SESSION}"}
}
```

In header values, `${NAME}` reads an environment variable and
`${DESHI_SESSION}` supplies the chat ID. deshi omits headers that use
`${DESHI_SESSION}` for requests outside a chat, such as model lists.

## Public catalog

Some servers return only model names. The CLI uses [models.dev](https://models.dev)
to supply missing APIs, limits, effort levels, and token prices. Your
settings and information from the server take priority.

| Setting | Behavior |
| --- | --- |
| Default | Use `https://models.dev/api.json`. |
| `DESHI_CATALOG=off` | Skip the download and ignore any cached copy. |
| `DESHI_CATALOG=URL` | Use another catalog in the same format, with its own cache. |

`deshi connect add` and `deshi chatgpt login` fetch the catalog only if
the cache is missing or more than a day old. Both commands report a slow
download and wait up to 30 seconds. If the download fails, deshi reports
the error and keeps the old copy. Chats and `deshi models` never fetch
the catalog.

The request includes `User-Agent: deshi` and identifies the cached copy.
It contains no API key, cookies, connection details, or model IDs. The
catalog server can see your IP address.

deshi first matches the provider at the connection URL. Otherwise, it
uses the maker in `MAKER/MODEL` or the maker the catalog identifies.
Dots and dashes match. If the match is ambiguous, deshi ignores it.

The [Go library](library.md#models-and-catalog) uses a catalog only when
the host configures one.

## Token prices

A numeric `usage.cost` from the server gives the USD amount, including zero.
Otherwise deshi estimates it from the first of these that has prices:

1. yours
2. the server's, where it lists them as LiteLLM does (`input_cost_per_token`)
3. the cached public catalog, for the model the reply names, then the one
   you picked

With an API key, the provider's catalog rates at the connection URL come
before the model maker's. For a subscription, deshi looks up the maker's
API rates instead of the plan's rates. If the catalog names no maker,
deshi can still price a bare model ID that only one provider lists.

Deshi never guesses which model an alias such as `loaf-latest` stands for.
If neither the server's prices nor its reply says, the cost stays unknown.

For a gateway with different rates, add prices to the model
in the connection's `models` object. These sample rates are USD per million
tokens.

```json
{"models":{"loaf":{"prices":{"input":2,"cache_read":0.2,"cache_write":3,"output":6}}}}
```

Tokens cached for an hour cost twice the `input` rate, unless you or the
server give another one: `cache_write_1h`, or
`cache_creation_input_token_cost_above_1hr` from LiteLLM. Only the
Messages API counts these tokens separately. Over the other APIs, deshi
prices all cache writes at that rate if it asked for an hour.

Without token counts or a rate for each kind of token used, the estimate
stays unknown. Use zero for a free category. Reasoning tokens are part of
output. Flat rates cannot capture volume discounts, long-context tiers
or extra service charges. Estimates stay separate from reported amounts.
Changes apply to future requests only.
