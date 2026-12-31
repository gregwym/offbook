# ADR 0042: One way for an assistant to read, change and undo

## Status

Accepted. Supersedes ADRs [0025](0025-unified-mcp.md), [0026](0026-correction-receipts.md), [0027](0027-ledger-offsets.md) and [0029](0029-unified-record-actions.md), and the limits on assistant writes in [0023](0023-confirm-reconciliation-differences.md). [ADR 0050](0050-one-undo.md) uses the same receipts for changes made in the web app. [ADR 0060](0060-named-assistant-keys.md) replaces the limit of one key per user.

## Context

The assistant interface had grown three keys with different catalogs, 57 actions behind four tools, and a separate preview, digest, approval and reversal for each kind of correction: offsets, withdrawals, openings, recovered bank entries, record edits. Each kind recognised only the situations it was written for, so a mistake outside them could not be corrected at all.

The owner asked for an assistant that can create, change, delete and refresh everything, with one undo.

## Decision

**One key** per user. It can do everything its owner can, apart from managing keys and sign-in and reading the web-only identity fields. [ADR 0060](0060-named-assistant-keys.md) replaces the single key with several named keys; [ADR 0064](0064-mcp-key-scopes.md) adds read-only Limited keys scoped by book and data category beside Full access keys.

**Four tools**: `read`, `change`, `undo`, `refresh`. A view is one function in `internal/mcptools`. Its Go input type is its schema. A Limited key only gets `read`, and each view declares the category it belongs to.

**One change path**, `internal/service/records`. A request is a list of edits to tables. The ordinary domain services apply them inside one database transaction, so the web app and the assistant follow the same rules. While that transaction has a receipt open, a database trigger writes each row that moved, before and after, to `record_changes`. Side effects such as recomputed positions are included without any code knowing about them.

- *Preview* runs the same change and rolls it back. It shows what will happen, not an estimate.
- *Retry* with the same `operation_id` returns the first receipt.
- *Undo* replays the receipt backwards. It checks each value it is about to restore. One that has changed since stops the whole undo. An undo has its own receipt, so redo is undoing it.

**Bank sync keeps what the owner decided.** An opening set by hand is marked acknowledged and an entry the owner deleted is marked as deleted by them. Sync leaves both alone. It no longer searches past receipts to find that out.

Offbook does not ask for approval. The client does, if its owner wants that.

## Consequences

To make a table editable, add its fields and actions to `tables.go` and its trigger in a migration. Preview, retries and undo come with it. To make something readable, add a view.

Undo goes through the database, not the services, so a table whose rows have effects outside the database must not be added.

Migration 81 keeps the key that could already write. Report-only and debug keys stop working. Receipts from before it can be read but not undone in one step.

See `internal/service/records/records_test.go` and `internal/mcptools`.
