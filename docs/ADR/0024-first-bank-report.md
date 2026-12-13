# ADR-0024: Wait for a usable first bank or card report

**Status:** Accepted for #831. Replaces only the first-report timing in decision 2 of [ADR-0023](0023-confirm-reconciliation-differences.md).

## Context

The first observation fixes the opening, even when no opening entry is necessary. [Plaid transaction sync](https://plaid.com/docs/api/products/transactions/) can return recent activity before its historical pull finishes. A reported balance can also include a pending deposit or exclude a pending charge. Always including or always excluding pending activity gives different openings for the same posted history.

## Decision

Apply activity and advance the cursor normally. For an account with neither an observation nor a live opening or adjustment, defer the first balance comparison in these cases:

- Account discovery alone reports a grant for transactions. Wait for combined sync. Balance-only discovery keeps its existing behavior.
- The final sync page supplies a status other than HISTORICAL_UPDATE_COMPLETE. A missing status preserves the previous behavior.
- Live pending Plaid entries through the report’s UTC day have a nonzero net amount. Use signed ledger amounts for both deposits and charges.
- The same import posts or removes a pending entry for this account. Account discovery reads the balance before transaction sync. Even with no pending entries left, the report may predate the change. Wait for a subsequent eligible report for this account only.

During that interval, show the ledger balance as unconfirmed. Discard the provisional report. Saving it as an observation would prevent establishing the opening later and expose an adjustment before the history is ready. Use the next eligible sync’s own report and activity together. Keep exact zero openings implicit. No additional provider request, scheduled job or schema change is needed.

## Consequences

Frequent pending activity may keep an account unconfirmed indefinitely. This is visible on the account and reconciliation pages. A completed history pull cannot rule out a stale balance, late activity, missing data or a failed import. Existing accounts still record reports and expose discrepancies without changing earlier openings. This decision does not repair old entries or change portfolios, manual accounts or statement imports.

See TestService_SyncItem_FirstBankReport for both reporting conventions, account discovery, partial history, a report that catches up one sync after posting, cursor continuity, an established zero opening and a replay.

[ADR-0025, correcting an existing bank opening](0025-unified-mcp.md#correcting-an-existing-bank-opening) covers approved corrections to older entries. It leaves the first-report timing and implicit zero unchanged.

[ADR-0030](0030-card-openings.md) replaces only the wait for history or pending settlements on a combined Plaid credit card import.
