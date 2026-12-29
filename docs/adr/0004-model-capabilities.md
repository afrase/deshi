# 0004. Discover model capabilities per connection

**Status** Implemented (retrospective)

## Context

Two servers can expose the same model through different APIs or impose
different token limits. Some servers list only model IDs. An earlier
version offered five reasoning efforts for every model, even when the
server accepted none of them.

## Decision

Keep model names and capabilities out of the code. Use each connection's
settings, the server's model list, and information the server gives in
refusals. Consult an optional [public catalog](../connections.md#public-catalog)
for missing details.

[Model selection](../../internal/connect/model.go) tracks the source of
the API, context window, and reasoning efforts separately. When the API
is uncertain, deshi sends the user's prompt over the most likely API.
It [switches APIs](../../internal/attempt/api.go) only after a refusal specific to that
API and only when the user permits automatic selection.

## Consequences

A user can configure a new model without waiting for a deshi release.
Some capabilities can remain unknown. A host can distinguish common
effort levels from levels that the server confirms for a particular model.

The CLI can make a separate network request for the catalog during
`connect add`. Users can disable it. The library requires an explicit
catalog URL. Neither needs the catalog service during a chat.

The [effort change](https://github.com/afrase/deshi/commit/6bcd6d1b617128be759235ceb96a5dd0238a4408)
removed the fixed choices. A [later change](https://github.com/afrase/deshi/commit/f9202d74a4beda8fedbbd5095456ba5f4d849799)
added the catalog as a fallback. The [catalog tests](../../internal/engine/catalog_test.go)
cover conflicts, failed downloads, and operation without a catalog.
