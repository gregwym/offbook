# ADR 0066: A Debug key reaches everything on the instance

## Status

Accepted 2027-01-01. Extends [ADR 0064](0064-mcp-key-scopes.md). The web app and every other key keep the rules of [ADR 0065](0065-household-sharing-levels.md).

## Context

Full access covers the records of the key's own user. Checking why another member's account does not reconcile needs that member's balance reports and bank originals, which no share includes. The person who runs the instance asked for a key that reads and writes all data on it without limits.

## Decision

**Debug is a third level**, beside Limited and Full access. It is stored as the single scope `debug`, which cannot be combined with others, so no migration is needed.

**Only an administrator can give it**, when creating a key or editing one in Settings → AI assistant access. Other users get a 403 and do not see the choice.

**`read`, `change`, `undo` and `refresh` take `user_id`.** The call then works as that user, through the same views and services, and a change keeps its receipt in that user's history. Any other key that sends `user_id` is refused.

**`sql` runs PostgreSQL statements on every table.** Only Debug keys see this tool. The statements of one call share one transaction, and `preview` rolls it back. It changes rows directly: balances are not worked out again and there is no receipt, so `change` with `user_id` remains the way to correct a ledger. Values come back as PostgreSQL text, which keeps amounts exact.

## Alternatives

- *Add balance reports to the `full_read` share.* It answers one question about one account and changes what members agreed to share.
- *Let Full access of an administrator reach everyone.* Every existing key would silently gain it.
- *Only `user_id`, without `sql`.* Tables without a view or a record type would stay out of reach.

## Consequences

- Whoever holds a Debug key can read and change everything stored, including sign-in hashes and encrypted bank tokens. Revoke it like any other key.
- An older build does not know the scope and gives such a key only the views every key has.

See `internal/mcptools/debug.go`, `TestDebugKey_ReadsAndChangesEveryUser`, `TestDebugKey_OnlyForAdministrators` and `MCPKeySection.test.tsx`.
