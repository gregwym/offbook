# ADR-0027: Offset posted flows and reverse by receipt

> Superseded by [ADR 0042](0042-one-change-path.md). Kept as history; the tools, keys and tests it names are gone.

Accepted for [#841](https://github.com/gregwym/offbook/issues/841).

## Context

A historical movement can distort holdings while its original evidence must survive. A trade would invent a cash leg. Confirming the latest balance difference would use the observation date. Editing the original would lose its signed amount and make later institution revisions harder to compare.

## Decision

[Direct access during iteration](0025-unified-mcp.md#direct-access-during-iteration) supersedes the gateway-only requirement below for this phase. Preview and receipt checks remain in force.

Extend [the unified catalog](0025-unified-mcp.md) with separately granted apply and undo tools. This supersedes only the assistant write restriction in [ADR-0023](0023-confirm-reconciliation-differences.md) for those two actions. Leave its sync and latest-difference behavior intact. Keep the unified key exclusively in Agent Gateway. Require personal approval on every write there. Direct possession of this key bypasses those approvals.

Rebuild the preview under the owner sync lock and account locks. Match its digest and all submitted lines. Derive amounts from the ledger. Append opposite system adjustments on the original dates and assets. Refresh affected positions in the [receipt transaction](0026-correction-receipts.md). Leave original entries, observations and source records alone.

Undo selects the entire group from the owner's receipt. Recheck source identity, both entry versions and their amounts, dates, assets and eligibility before removing just those adjustments. Never infer authority to delete an arbitrary adjustment from permission to post an offset.

## Consequences

An unchanged retry returns the existing receipt. A different operation ID cannot offset an original with an outstanding offset. A later source change or manual edit can leave an offset needing review. Receipt lookup flags an unverified pair and undo stops until the evidence can be reconciled. No automatic follow-up booking. Removing access or rolling back the image does not undo bookings. Preserve receipts with the ledger.

See `TestMCPUnified_OffsetAndUndo`, `TestPlaidSecurityTransfers_ReplayFromRetainedSources`, `TestMCPDebugKey_IndependentOwnedRead` and `TestCorrectionReceipts`.

## Adjustment withdrawal

A later institution correction can invalidate an offset while leaving its quantity in the ledger. Keep the refusal to undo that original receipt automatically. Show affected offset IDs separately from observation checkpoints in the unified reconciliation read. Use the same checks when reading a receipt.

Extend the exception to [ADR-0023](0023-confirm-reconciliation-differences.md) with a separate deletion grant under [ADR-0025](0025-unified-mcp.md). The owner may explicitly select system adjustments, including a stale offset, for a new preview and approval. Exclude pending, paired and imported entries. Only a withdrawal order accepts this selection. The original offset remains linked to its withdrawal and reserved against double posting.

Keep the deleted row and record the deletion time, version and evidence fingerprint with the [receipt](0026-correction-receipts.md). Bind evidence to the original entry, relevant source revisions, linked observation and prior restorations. Reversal needs a new preview of the whole withdrawal receipt. Restore the same unchanged rows only if their evidence still matches and no replacement adjustment uses the same observation. Recreating entries from a receipt would lose user metadata. Restoration can bring back the original discrepancy. Restoring one member also invalidates earlier previews for reversing the whole offset group, even when the row version and quantity are unchanged.
