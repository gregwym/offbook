# ADR-0027: Offset posted flows and reverse by receipt

Accepted for [#841](https://github.com/gregwym/offbook/issues/841).

## Context

A historical movement can distort holdings while its original evidence must survive. A trade would invent a cash leg. Confirming the latest balance difference would use the observation date. Editing the original would lose its signed amount and make later institution revisions harder to compare.

## Decision

Extend [the unified catalog](0025-unified-mcp.md) with separately granted apply and undo tools. This supersedes only the assistant write restriction in [ADR-0023](0023-confirm-reconciliation-differences.md) for those two actions. Leave its sync and latest-difference behavior intact. Keep the unified key exclusively in Agent Gateway. Require personal approval on every write there. Direct possession of this key bypasses those approvals.

Rebuild the preview under the owner sync lock and account locks. Match its digest and all submitted lines. Derive amounts from the ledger. Append opposite system adjustments on the original dates and assets. Refresh affected positions in the [receipt transaction](0026-correction-receipts.md). Leave original entries, observations and source records alone.

Undo selects the entire group from the owner's receipt. Recheck source identity, both entry versions and their amounts, dates, assets and eligibility before removing just those adjustments. Never infer authority to delete an arbitrary adjustment from permission to post an offset.

## Consequences

An unchanged retry returns the existing receipt. A different operation ID cannot offset an original with an outstanding offset. A later source change or manual edit can leave an offset needing review. Receipt lookup flags an unverified pair and undo stops until the evidence can be reconciled. No automatic follow-up booking. Removing access or rolling back the image does not undo bookings. Preserve receipts with the ledger.

See `TestMCPUnified_OffsetAndUndo`, `TestPlaidSecurityTransfers_ReplayFromRetainedSources`, `TestMCPDebugKey_IndependentOwnedRead` and `TestCorrectionReceipts`.
