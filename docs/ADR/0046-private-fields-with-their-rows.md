# ADR 0046: Private fields live with the row they describe

## Status

Accepted. Supersedes [ADR 0003](0003-pii-isolation-table.md) and [ADR 0009](0009-pii-orphan-cleanup-policy.md). Encrypted keys and tokens ([ADR 0010](0010-plaid-token-encryption.md)) and consent before a statement is sent to an AI provider ([ADR 0019](0019-ai-assisted-statement-import.md)) are unchanged.

## Context

One table, `pii_store`, held every value that might identify someone: a row per field, with an entity type and an ID that nothing checked. It was meant to stop an assistant that queried the database from reaching account numbers. That assistant is gone. AI requests are built from named fields, and MCP reads fixed views.

Meanwhile the table had filled with something else. Bank records and imported statement lines were stored there too, although the same descriptions and amounts sit in `transactions`. Each read of them needed a second query or a join on two text columns, deletes needed triggers, and tests watched which packages imported which. All of it was in the same database, under the same password, in the same backup, so it protected nothing that the rest did not.

## Decision

**A value is stored with the row it describes.** A bank record keeps its text in `plaid_source_rows`, and an imported line keeps its original in `activity_evidence`.

**Who an account belongs to has a typed table**, `account_identities`: holder, account number, routing number and address, one row per account. It is separate from `accounts` because account rows are listed, reported, copied into correction receipts and shown over MCP. Reading an account never brings these along.

**One screen reads them.** `GET` and `PATCH /accounts/:id/identity` serve the owner's account form, which asks when the section is opened and saves only the fields that changed. No list, report, household page, MCP view or AI request includes them. Bank sync writes only the holder name. SQL logs show slow and failed statements with placeholders instead of values, for every table.

**Lifetime follows the row.** Hiding an account keeps its details, since the account can come back. Removing the row removes them through the foreign key.

## Alternatives

- *Columns on `accounts`.* Fewer tables, but every place that copies or prints a whole account would have to leave them out.
- *Encrypt these fields.* The key would sit next to the database, as for tokens. Unlike a token, a printed account number gives no access on its own.

## Consequences

An empty field now clears what was saved.

Migration 86 copies every value into its new place and drops the old table with its triggers. Going back restores it.

See `TestAccountService_Identity` and `AccountIdentityPanel.test.tsx`.
