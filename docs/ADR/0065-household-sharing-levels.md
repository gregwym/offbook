# ADR 0065: Two household sharing levels — in reports, or fully readable

## Status

Accepted 2026-12-31 (#1283). It replaces the sharing levels of [ADR 0006](0006-multi-tenant-model.md), [ADR 0008](0008-household-aggregation-layer.md) and [ADR 0044](0044-one-book.md). The one book stays.

## Context

A household used to share an account in one of three ways: `private`, `balance_only` or `balance_and_txns`. `balance_only` counted the balance toward net worth but left the account out of household income, spending, budgets and investment returns. `balance_and_txns` counted all numbers, but the household could not open any transaction detail, while Insights already showed merchants and recurring charges from those accounts. Greg asked for household reports that aggregate both members' finances, and chose two levels on 2026-12-30 23:56 PST: "参与家庭报表" and "完全可读".

## Decision

Every account is shared at one of two levels (absence of a row is still private):

- **`reports_only`** ("In household reports"): the account counts in every household report and plan — net worth, income, spending, categories, cash flow, budgets, goals, investment totals, gain and return — and its name and balance are listed. Its transactions, merchants, recurring charges, holdings and line detail stay private; a missing price marks the total incomplete without naming the asset.
- **`full_read`** ("Fully visible"): everything above, and household members may read its merchants, recurring charges, holdings, investment activity and, read-only, the transactions behind the numbers. Writes stay with the owner.

**The book decides.** `household.Service.Book` puts every shared account in `Balances` (numbers that count) and only `full_read` accounts in `Flows` (names, holdings, line detail). `Book.Counts` and `Book.Names` expose the two questions, and `Book.ReportsOnlyAccounts` names those that count without being named. Summary queries aggregate over `Balances`; merchant, recurring, holding and activity queries read `Flows`. Budget improvement suggestions count what counts in the budget (`Counts`), not what may be named. Every report, budget, goal and MCP view already takes a `Book`, so none gets its own rule.

**Names only from readable accounts.** Beside merchant, recurring, holding and investment activity lists the page says that reports-only accounts are included in totals but not listed. The merchant ranking adds one closing row, "From accounts shared for reports only", holding the net spending of those accounts, so its rows add up to the book's spending. Asking for a reports-only account by id or filtering by its merchant or account is refused with a generic message.

**Migration and old pages.** Migration 000111 rewrites both old values to `reports_only` — a `balance_and_txns` share never promised line detail, so it cannot silently widen — and changes the CHECK constraint to (`reports_only`, `full_read`). `PUT /accounts/:id/shares` accepts only `private`, `reports_only` or `full_read`; an old page sending `balance_only` or `balance_and_txns` gets a 400 that asks to refresh and choose again, and the stored level does not change. New accounts are not shared.

The second batch opens the report detail drawer for fully readable accounts plus one total line for reports-only accounts, read-only account transactions, and the settings table with a bulk set.

## Consequences

- Any household report counts every shared account; what changes is only whether names and line detail may be read.
- `docs/db/schema.md` changes the CHECK constraint after `make schema`.
- Tests: `TestHouseholdReportsShowOnlyWhatIsShared`, `TestHouseholdReports_OnlySharedCategoryTotals`, `TestHouseholdSharingLevels_*`, `TestPortfolio_HouseholdTotalsCoverReportsOnlyWithoutNames`, `TestLoanEntries_ReportsOnlyHouseholdShareCountsTotalsAndPrivateHidesThem`, `TestMergeBudgetCountsReportsOnlyHouseholdSpending`, `TestMigration000111_HouseholdSharingLevels`, `AccountVisibilityChip.test.tsx`, `InvestmentsPage.test.tsx`.
