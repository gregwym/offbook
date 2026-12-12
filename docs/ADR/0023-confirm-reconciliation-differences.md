# ADR-0023: Confirm reconciliation differences before posting

**Status:** Accepted for #804, 2026-12-12. Partially supersedes [ADR-0017](0017-event-sourced-quantity.md). The [polling schedule](0021-plaid-polling-sync.md) is unchanged.

## Why change

A bank can report a new balance before the matching activity arrives. A second pull can repeat the same report. Posting an adjustment and later reversing it makes the register harder to explain. Moving the opening instead silently rewrites month-end history. Showing the report as the main balance would also disagree with a rebuild from transactions.

## Decision

1. Derive positions and month-end net worth from the ledger. Show the institution’s figure separately. Include a holding without a verified opening at its ledger quantity and mark incomplete coverage. Missing or stale prices remain unpriced. A missing cash report supplies no amount, even in an otherwise complete portfolio.
2. Preserve genuine observations. At the first report for an account and asset, subtract booked activity through the report’s UTC day to determine the opening. Include transactions available in the same import. A first exact match also establishes history, without a zero entry. An existing opening or earlier report prevents a second opening. Keep the original opening fixed when older activity arrives later.
3. For bank sync, holdings, statement import and manual balance updates, compare the latest report for each asset with that day’s ledger, including the opening. Group current differences by account. Older reports remain available for investigation. Do not store a pending transaction. Re-evaluating after a missing entry arrives removes a resolved difference. The previous percentage threshold still describes legacy review metadata only.
4. Show related entries since the last match, including possible duplicates, pending activity and late arrivals. These are clues. A person or read-only assistant can investigate them. Correct missing or duplicate activity first.
5. The owner previews the dated amount and the effect on the current ledger. On confirmation the server locks the position and rechecks ownership, latest observation, current quantity, difference and prior confirmation. A stale, changed, resolved or repeated request cannot post. A successful request writes one acknowledged adjustment linked to the observation, dated to the reported day, and refreshes the position in the same transaction.

6. A confirmed adjustment inherits the import job of its source report, if any. Undoing that import removes its reports, transactions, openings and linked adjustments together. Importing the statement again requires a fresh review of any remaining difference.

## Consequences

A difference can persist across pulls. No delay or amount threshold authorizes a write. Reconciliation history and acknowledgments remain available. Acknowledging a previous adjustment changes only its review metadata. A confirmed adjustment affects quantity and net worth from its date and remains excluded from spending and income.

No schema change, new institution request, assistant write permission or cleanup of prior adjustments is required. Corrections to existing accounts require separate authorization. See the owner route test, account balance tests, Plaid history and relink fixtures, statement import and undo tests, and the manual balance journey in acceptance.
