# ADR-0026: Store a correction receipt with its ledger changes

> Superseded by [ADR 0042](0042-one-change-path.md). Kept as history; the tools, keys and tests it names are gone.

Part of [#841](https://github.com/gregwym/offbook/issues/841) under the access rules in [ADR-0025](0025-unified-mcp.md).

## Context

An approval can complete while the caller loses the response. A gateway log cannot tell whether the database committed. An archived recovery has a source row, but an opening change or offset can have no archive or import job.

## Decision

Migration 64 adds one table. Within the existing per-owner Plaid ledger lock, check the operation ID hash before running the database change. Store the receipt in that transaction. Matching retries return the recorded result, including any later reversal link. Reject a different request digest or reversal target for the same operation. A reversal gets its own receipt linked to one original for that owner. Never reverse a reversal.

The writer must compute the digest from the request, recheck evidence and ownership and reject business duplicates even with a fresh operation ID. The transaction helper covers local database work only. No public writer ships with this migration.

The unified key can read a receipt by ID or operation ID for its owner. Store a list of typed changes with internal IDs, dates and exact amounts. An absent side differs from zero. Omit operation IDs, digests, private account fields and source payloads from responses. Read historical values as recorded. A later source change still requires fresh verification before any new action.

## Consequences

A missing result can mean an uncommitted transaction. Check again with the same operation ID. Keep the table on application rollback. Dropping it destroys replay protection and reversal history without reverting any ledger entries. Restore receipts and ledger together from a consistent backup.

See `TestCorrectionReceipts`, `TestMCPUnified_CorrectionReceipt` and `TestMCPDebugKey_IndependentOwnedRead`.

[ADR-0027](0027-ledger-offsets.md) uses this transaction for offsets and reversals. It adds version timestamps to the stored changes and a computed review warning to active offset receipts.

[ADR-0027, adjustment withdrawal](0027-ledger-offsets.md#adjustment-withdrawal) records the deletion time and a fingerprint of the supporting evidence on a withdrawal. The operation hash and request digest stay private.

[ADR-0025, selected bank originals](0025-unified-mcp.md#selected-bank-originals) uses one receipt for a selection and checks bank revisions again on lookup and reversal. The field order of the approved order is part of its digest. Keep it independent of the preview selector. See `TestCorrectionReceipts` for replay of a source-linked offset.

[ADR-0025, correcting an existing bank opening](0025-unified-mcp.md#correcting-an-existing-bank-opening) adds the owner-confirmed period and signed totals to opening changes in the existing receipt. No statement text is stored.

[ADR-0029](0029-unified-record-actions.md) extends the typed changes with selected business values for record reversal. Existing ledger changes retain their original shape.
