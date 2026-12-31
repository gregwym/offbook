# ADR 0060: Several named assistant keys per user

## Status

Accepted. Replaces "one key per user" in [ADR 0042](0042-one-change-path.md). Everything else in that decision stands.

## Context

With one key, a second assistant had to share it, or a new key disconnected the first.

## Decision

A user has any number of keys, each a row in `mcp_keys` with its own identity, a name, and the times it was created and last used. The name is only a label: revoking goes by the row's ID. Every key could do exactly what the one key could; [ADR 0064](0064-mcp-key-scopes.md) keeps that as Full access and adds read-only Limited keys scoped by book and data category. Only the digest is stored, made as before, and the key is shown once.

Migration 101 moves each stored digest into its own row, so a connected assistant needs no new setup. Its creation and last use were never recorded and are shown as unknown.

`/me/mcp-key` is gone, replaced by `/me/mcp-keys`. A page opened before the upgrade gets an error instead of replacing or revoking a key it does not know about.

## Alternatives

- *Keep the old route beside the new one.* Its Replace and Revoke mean "the only key", which no longer exists.

See `TestMCPKey`, `TestKeySettings`, `TestMigration000101_NamedMCPKeys`, `MCPKeySection.test.tsx` and `acceptance/settings/mcp-keys.spec.ts`.
