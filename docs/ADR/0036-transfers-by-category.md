# ADR 0036 · Reports recognize transfers by category

Accepted for [#814](https://github.com/gregwym/offbook/issues/814). Replaces the report exclusion of proposed pairs from #371, #447 and #510. Transfer matching, confirmation, dismissal and unlinking remained at the time.

> **Superseded in part by [ADR 0039](0039-reconciliation-unmatched-transfers.md) (#937):** the **Possible transfers** queue, confirmation, dismissal and their routes, MCP actions and history view are removed. Category-based reporting remains; reconciliation hints for one-sided Transfer rows now live under a mismatched checkpoint and are computed on read. [ADR 0045](0045-one-connection-per-account.md) removed the remaining links between transfer rows and the `is_transfer` flag.

> **Extended by [ADR 0047](0047-investment-categories.md):** Investment Buys and Investment Sells are left out in the same way.

## Context

`spend_lines` excluded a row when it was flagged `is_transfer`, when an unconfirmed opposite-amount row existed in another account within three days, or when it was in the Transfer category. The amount check ran a correlated lookup for every row on every report, so Insights, recurring charges and the spending drill-down slowed as history grew. It also excluded unrelated rows that happened to share an amount, such as a paycheck and a purchase. Owners already file their real transfers under Transfer, so the category is the reliable signal.

## Decision

* Reports, budgets, household aggregates and recurring detection leave out a line only when it is in the system Transfer category or one of its subcategories, or when its transaction is hidden. Each split line follows its own category. `is_transfer` and amount matching no longer affect reports.
* `txn_in_transfer_category` includes children of Transfer. `txn_is_proposed_transfer` is dropped.
* **Possible transfers** still proposes opposite-amount pairs. A proposed pair counts in income and spending only while at least one of its rows still counts in reports (not already in Transfer or a child category, not hidden or split entirely under Transfer); the banner and chip count only those pairs, and the review modal lists them first with a **Still counts** label. Confirming links the pair and files both rows under Transfer as a manual pick; split lines keep their own categories, so a line outside Transfer still counts. **Not a transfer** only stops the suggestion. Unlinking clears the link and keeps the category, because the previous category is not recorded.
* The automatic AI categorization worker leaves a flow out only when it is in Transfer or one of its subcategories, hidden, split, restored, or already a user decision. The same protection applies to Organize. The organizer also lists unreviewed Transfer rows so they can be marked reviewed without a category change, and never sends them to a model (#939). Marking them reviewed leaves **Possible transfers** unchanged. A row that only shares an amount, or carries an old `is_transfer` flag or pair link without the category, gets a category decision like any other row, and the AI pass may send it to the configured provider.

## Consequences

* A transfer whose two rows are not both under Transfer counts on the side that is not. Reconciliation hints for unmatched Transfer rows need separate design, because money can move to accounts Offbook does not track.
* The Transactions page decides "already out of spending" by the Transfer category only. It does not yet look at subcategories.
* Migration 000070 is reversible; the down migration restores the 000038 view and the 000042 function.

## Evidence

See `TestSpending_TransferByCategoryOnly`, `TestTransactionRepository_List_SpendingLens`, `TestTransactionRepository_CategorizationScope_TransferRule`, and `TestDashboard_Summarize_ConfirmedTransferExcludedFromIncomeAndSpending`. The candidate and dismissal tests named here before #937 were removed with that queue; see ADR 0039.
