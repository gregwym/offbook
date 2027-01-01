# ADR 0065: Two household sharing levels — in reports, or fully readable

## Status

Accepted 2026-12-31 (#1283). It replaces the sharing levels of [ADR 0006](0006-multi-tenant-model.md), [ADR 0008](0008-household-aggregation-layer.md) and [ADR 0044](0044-one-book.md). The one book stays. Changed 2027-01-01: reports-only accounts show every summary, and members have full access to their own accounts in the household.

## Context

A household used to share an account in one of three ways: `private`, `balance_only` or `balance_and_txns`. `balance_only` counted the balance toward net worth but left the account out of household income, spending, budgets and investment returns. `balance_and_txns` counted all numbers, but the household could not open any transaction detail, while Insights already showed merchants and recurring charges from those accounts. Greg asked for household reports that aggregate both members' finances, and chose two levels on 2026-12-30 23:56 PST: "参与家庭报表" and "完全可读".

## Decision

Every account is shared at one of two levels (absence of a row is still private):

- **`reports_only`** ("In household reports"): the account counts in every household report and plan, and every summary shows it by name: balance, categories, merchants, recurring charges, holdings, gain and return. Only its transactions, one by one, stay private. A merchant is the name its owner's list shows ([ADR 0058](0058-csv-display-names.md#every-source-and-reports)).
- **`full_read`** ("Fully visible"): everything above, and household members may read its transactions and investment activity, read-only. Writes stay with the owner.

**The book decides.** `household.Service.Book` puts every shared account in `Balances`, and every summary reads that list, names included. `Listed` holds the accounts whose transactions the reader may see one by one: `full_read` accounts and the reader's own shared accounts. `Book.ReportsOnlyAccounts` is the difference. Every report, budget, goal and MCP view already takes a `Book`, so none gets its own rule.

**Members own their data in the household too (2027-01-01).** Whatever level a member chose, they see and edit their own transactions from the household pages, as in their own book. Their accounts that are not shared stay out of every household figure, so all members read the same totals; household Insights lists those accounts separately, as not shared, for their owner alone.

**Migration and old pages.** Migration 000111 rewrites both old values to `reports_only` — a `balance_and_txns` share never promised line detail, so it cannot silently widen — and changes the CHECK constraint to (`reports_only`, `full_read`). `PUT /accounts/:id/shares` accepts only `private`, `reports_only` or `full_read`; an old page sending `balance_only` or `balance_and_txns` gets a 400 that asks to refresh and choose again, and the stored level does not change. New accounts are not shared.

**Opening the detail (batch 2).** Household Reports and Insights open the same read-only detail drawer as the personal side. `GET /reports/transactions?scope=household` takes the same filters and groupings as the personal report, over shared accounts only; an account that is not shared matches nothing. Totals, counts and groups cover every shared account. Rows come from `Listed`, and what reports-only accounts of other members add to the selection is given as one amount, `reports_only_amount`, and shown as the trailing line "From accounts shared for reports only", so the footer equals the report figure. Rows in the reader's own accounts open the editor; other rows are read-only. `GET /household/accounts/:id/transactions?limit&offset` reads all entries (flows, transfers, repayments, trades, openings, adjustments and hidden rows) of a fully visible shared account, paged newest first, read-only; every other account, hidden account, former member and non-member gets the same 404 as a nonexistent id. The household settings table reads the caller's own visible accounts and levels with one `GET /household/account-shares`, uses the same `VisibilityMenu` as the account page chip, can set every account to one level at once through the ordinary per-account `PUT`, and a failed save keeps that row's old level and says why while the other rows stand. New household reads keep a constant query count as accounts and rows grow, so the query guard covers them. The account page chip and the settings table describe the two levels alike.

**Why names moved (2027-01-01).** The first version kept merchants, recurring charges and holdings of reports-only accounts private and closed the merchant list with one combined row. Greg: 「一个账户如果include在report里，除了不显示流水，分类和merchant等任何aggregate形式应该都能展示。」 A summary with a part left out answered fewer questions than the accounts were shared for.

## Consequences

- Any household report counts every shared account; what changes is only whether its transactions may be read one by one.
- `docs/db/schema.md` changes the CHECK constraint after `make schema`.
- Tests: `TestHouseholdReportsShowOnlyWhatIsShared`, `TestHouseholdReports_OnlySharedCategoryTotals`, `TestHouseholdSharingLevels_*`, `TestHouseholdBatch2_*`, `TestPortfolio_HouseholdTotalsCoverReportsOnlyWithoutNames`, `TestLoanEntries_ReportsOnlyHouseholdShareCountsTotalsAndPrivateHidesThem`, `TestMergeBudgetCountsReportsOnlyHouseholdSpending`, `TestMigration000111_HouseholdSharingLevels`, `AccountVisibilityChip.test.tsx`, `HouseholdSettingsPage.test.tsx`, `InsightsPage.test.tsx`, `InvestmentsPage.test.tsx`, `acceptance/household/sharing-details.spec.ts`.
