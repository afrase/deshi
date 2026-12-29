# 0006. Keep the ChatGPT login in the HTTP client

**Status** Implemented

## Context

OpenAI lets a program use the ChatGPT plan of a user who signs in. The
server speaks the Responses API, with differences. Tokens last an hour and
each refresh token works once. The model list has its own format, tools go
in a different place, and some request fields and errors differ.

deshi treats every server alike. Checks for one vendor in the loop, the
adapters or the model list would spread with each change at OpenAI.

## Decision

Everything specific to OpenAI's login is in [internal/chatgpt](../../internal/chatgpt).
Its [HTTP client](../../internal/chatgpt/plan.go) adds the token, adapts the
request, and turns the model list and errors into the usual formats. The
Responses adapter does not know about the login.

The [harness](../../internal/engine/chatgpt.go) uses a connection's `Account`
field to choose the client. A few [hooks](../../internal/engine/connection.go)
keep a key and a login from replacing each other, sign out on delete, and
take tokens out of error messages. For an account,
[pricing](../../internal/engine/prices.go) uses the model maker's public
API rates for estimates, not the plan's rates. Only a server report
counts as an actual cost.

Tokens go in the system key store, as API keys do. The refresh runs under
the store's lock between processes, so two programs never use the same
refresh token. A [file without secrets](../../internal/chatgpt/chatgpt.go)
tells other programs about a login or logout.

deshi registers under its own name through OpenAI's dynamic registration.
It never reads another program's login.

## Consequences

If OpenAI changes the flow, the change stays in one package. To remove the
feature, delete the package, the [public methods](../../chatgpt.go), their
implementation in `internal/engine`, the CLI command, and a few hooks.

The client rewrites request bodies, so the logged request differs from the
one sent. The [tests](../../internal/engine/chatgpt_test.go) use a
[fake](../../internal/chatgpt/chatgpttest/openai.go) written from OpenAI's
documentation. They cannot show that OpenAI accepts the requests.
