# ADR 0039 · Reconciliation lists one-sided transfers on read

Accepted for [#937](https://github.com/gregwym/offbook/issues/937). Supersedes the transfer-pairing queue, confirmation and dismissal parts of [ADR 0036](0036-transfers-by-category.md). Category-based reporting remains.

> [ADR 0045](0045-one-connection-per-account.md) removed the links this ADR kept between transfer rows, unlinking, and the table of dismissed suggestions. The hint under a mismatched checkpoint is unchanged.

## Context

ADR 0036 made the Transfer category the only report signal and left a separate **Possible transfers** review queue that proposed opposite-amount pairs, asked the owner to confirm or reject each one, and stored dismissals. Owners still saw that queue and asked why Offbook needed to record whether a row is a transfer at all, rather than reading the transaction data. Money can also move to accounts Offbook does not track, so a one-sided Transfer row is useful evidence only when a reported balance disagrees with the ledger.

## Decision

* Remove the transfer pairing queue: the Transactions entry and modal, the `/transfers/candidates`, `/transfers/confirm` and `/transfers/dismiss` routes, the `confirm_transfer` and `dismiss_transfer` MCP actions, and the `transfer_candidates` history view. `TransferMatchingService` keeps only unlinking. No migration is added and no stored data is deleted.
* Keep existing links (`transfer_pair_id`), inline unlink, trade pairing, the `transfer_match_dismissals` table.
* When an account reconciliation checkpoint has a nonzero difference, compute on read the account's live, non-hidden, unpaired rows in the Transfer category or a child category dated after the previous checkpoint's day (or from the account's first row for the first checkpoint) through this checkpoint's day. List a row only when no live unpaired row in another of the user's accounts (including manual accounts) has the same asset, the exact opposite amount and a date within five days. Each entry carries id, date, description and amount; a zero difference omits the field. Nothing is written and balances, attention, Organize, categories and reports are unchanged.
* The reconciliation difference card shows those rows under **Transfers with no matching entry on the other side** with “These may explain the difference. Nothing is changed.” Each row links to that transaction (`?transaction=<id>` on the account's Transactions page).
* A transaction-list query may now carry `transaction_id` so the focused row is loaded regardless of its page.

## Consequences

* New transfers are recognized by their bank description and category, not by recorded pairs. The queue no longer asks for confirmations or dismissals; existing dismissals stay in the database and nothing reads them.
* A one-sided transfer to an untracked external account can appear as a possible reason for a balance difference without changing anything. A counterpart in another account within five days suppresses the hint even if that row is in another category.
* The report runs one extra read query per mismatched checkpoint; matching checkpoints do not query.

## Evidence

See `TestReconciliationService_UnmatchedTransfers`, `TestReconciliationService_Report`, `TestSpending_TransferByCategoryOnly`, `ReconciliationPage.test.tsx`, `TransactionsPage.test.tsx` and `acceptance/transactions/unmatched-transfers.spec.ts`.
