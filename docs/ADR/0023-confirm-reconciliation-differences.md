# ADR-0023: Confirm reconciliation differences before posting

**Status:** Accepted for #804, 2026-12-12. Partially supersedes [ADR-0017](0017-event-sourced-quantity.md). [ADR-0024](0024-first-bank-report.md) replaces only the first-report timing in decision 2 for linked bank and card activity. [ADR-0028](0028-linked-card-statements.md) supersedes decisions 3–5 for live reports on Plaid credit cards. The [polling schedule](0021-plaid-polling-sync.md) is unchanged.

[ADR 0031](0031-plaid-holding-links.md) supersedes only the current valuation of split and owner-matched Plaid holdings. The original ledger and closed-month rules still apply.

[ADR 0051](0051-statements-settle-balances.md) settles differences with a statement in bank, card and loan accounts without the owner.

## Why change

A bank can report a new balance before the matching activity arrives. A second pull can repeat the same report. Posting an adjustment and later reversing it makes the register harder to explain. Moving the opening instead silently rewrites month-end history. Showing the report as the main balance would also disagree with a rebuild from transactions.

## Decision

1. Derive positions and month-end net worth from the ledger. Show the institution’s figure separately. Include a holding without a verified opening at its ledger quantity and mark incomplete coverage. Missing or stale prices remain unpriced. A missing cash report supplies no amount, even in an otherwise complete portfolio.
2. Preserve genuine observations. At the first report for an account and asset, subtract booked activity through the report’s UTC day to determine the opening. Include transactions available in the same import. A first exact match also establishes history, without a zero entry. An existing opening or earlier report prevents a second opening. Keep the original opening fixed when older activity arrives later.
3. For bank sync, holdings, statement import and manual balance updates, compare the latest report for each asset with that day’s ledger, including the opening. Group current differences by account. Older reports remain available for investigation. Do not store a pending transaction. Re-evaluating after a missing entry arrives removes a resolved difference. The previous percentage threshold still describes legacy review metadata only.
4. Show related entries since the last match, including possible duplicates, pending activity and late arrivals. These are clues. A person or read-only assistant can investigate them. Correct missing or duplicate activity first.
5. The owner previews the dated amount and the effect on the current ledger. On confirmation the server locks the position and rechecks ownership, latest observation, current quantity, difference and prior confirmation. A stale, changed, resolved or repeated request cannot post. A successful request writes one acknowledged adjustment linked to the observation, dated to the reported day, and refreshes the position in the same transaction. A difference that looks like a stock split is recorded as one instead, see [ADR 0053](0053-history-of-an-investment-account.md).

6. A confirmed adjustment inherits the import job of its source report, if any. Undoing that import removes its reports, transactions, openings and linked adjustments together. Importing the statement again requires a fresh review of any remaining difference.

## Evidence for a closed holding (#733)

A later Plaid portfolio can establish a zero report for a previously reported security, even without investment transactions. An explicit zero quantity and an omitted security require the same evidence. Require the same account, resolved holdings with quantities and values in its quote currency, and agreement with the reported total. Available cash or a margin loan without a cash holding prevents this inference. An omitted account or partial coverage leaves the earlier report in place and surfaces a sync warning. A transfer alone cannot establish a first opening. The existing first-opening path for a documented sale still requires a complete portfolio.

For example, if a portfolio with cash and nine shares later reports only cash covering the whole account, the owner sees a zero report against nine booked shares. Only a booked sale or an owner-confirmed correction changes the ledger. See `TestBrokerageClosedHolding` and `TestPlaidInvestmentHistory_CombinedAndScheduledSync`.

### Broker rounding and omitted sales (#902)

Sum the institution values at full precision. Accept an exact match or a nonzero reported total equal to the sum rounded once to the currency’s accounting precision. Keep the reported total intact. A more precise discrepancy, unknown currency precision or a zero total requires exact equality. No tolerance applies to quantities. For example, USD 100 and USD 12.348 support a report of USD 112.35 but not USD 112.34 or USD 112.349.

After booking activity, revisit unconfirmed holdings even when the current response has no new trades. If a security is absent and the ledger is negative, verify the outgoing quantities against booked ordinary sales. A short sale or missing evidence cannot establish an opening. Keep unconfirmed quantities marked as such and reserve price suggestions for confirmed holdings. See `TestCompletePortfolios_ReportedPrecision` and `TestBrokerageRoundedSales`.

## Split holdings and first reports (#832)

[Plaid reports quantity as a total](https://plaid.com/docs/api/products/investments/#investmentsholdingsget). Group rows within one account. Count identical reports for the same security once. If rows for that security disagree, do not choose one or add them, even when their values sum to the account balance. Keep the original trade history. Distinct security IDs mapped to one asset can contribute separate quantities when the portfolio total checks out.

Linked Institutions warns about skipped balances even on the first sync. A known security with a missing quantity still allows verified trades and explicit cash to be recorded, even with no positive holdings. An entirely missing portfolio still fails sync. A first explicit security zero needs the same portfolio coverage as a later closure. Otherwise a partial report could prevent the first verified opening. Direct cash reports remain independent. See `TestPlaidInvestmentHistory_FirstOpening` and `TestBrokerageClosedHolding`.

## First empty portfolio (#749)

The last sync status and timestamp cover an entire connection. A bank transaction sync can advance both before a brokerage has sent any holdings. A later connection error can also hide a successful empty snapshot.

For an active linked portfolio with no positions or ledger entries, materialize the existing ledger fold in the account currency when the complete holdings response explicitly reports a matching zero total with no holdings, available cash or margin loan. This gives the account a zero position without recording a cash observation or touching the ledger. Zero quantities stay out of allocation and holdings lists. A later error remains visible independently. See `TestBrokerageSyncReportsMissingHoldingsAndRecovery`.

Without a position, the account awaits holdings. Older empty portfolios with no saved position can show as pending until the next confirmed snapshot. Do not backfill them from connection status. Apply this coverage only to the current overview and latest month, within the visible account set. See `TestNetWorthPendingPortfolio`.

## Consequences

A difference can persist across pulls. No delay or amount threshold authorizes a write. Reconciliation history and acknowledgments remain available. Acknowledging a previous adjustment changes only its review metadata. A confirmed adjustment affects quantity and net worth from its date and remains excluded from spending and income.

No schema change, new institution request, assistant write permission or cleanup of prior adjustments is required. Corrections to existing accounts require separate authorization. See the owner route test, account balance tests, Plaid history and relink fixtures, statement import and undo tests, and the manual balance journey in acceptance.

[ADR 0042](0042-one-change-path.md) lets an assistant change the same records as the web app. The rules for sync above are unchanged.

[ADR-0030](0030-card-openings.md) replaces only the fixed opening and implicit zero rules for the first combined Plaid card import.

[ADR 0032](0032-activity-evidence.md) supersedes this decision for the correction of a confirmed opening and its proven adjustments.

## Investment holdings late history (#901)

An automatic investment opening created from a holdings report without its own booked activity may absorb later-booked activity that the original report already included. This exception requires the same owner, account and asset, the automatic opening linked to that asset's first Plaid report with no competing reconciling entry, and a valid new source. A trade must arrive with both fresh reciprocal legs, and the opening, booked activity and original report quantity must reconcile for every leg. Only the signed net of eligible fresh rows is subtracted from the opening once, and its date moves to the earliest eligible activity; replay creates nothing new and does not deduct again.

Activity dated before the report's local calendar day may be absorbed; activity on the same local day, and activity on the report's UTC day, needs explicit coverage evidence from a booked ingestion record tied to the opening. Without that evidence same-day activity remains a difference. Openings with original activity keep the existing evidence rule. Partial or conflicting reports, acknowledged or confirmed openings, correction receipts, import-protected openings, withdrawals, adjustments and other protected entries keep their original differences. Existing rows are not batch-rewritten; replay, upgrade or a timezone change alone leaves their dates unchanged, while genuinely new eligible history follows the same evidence rule. See `TestPortfolioOpeningLateActivity`.

An absorbed investment row is linked to its opening's report. If the provider later cancels the row, its signed amount is added back to that opening once and the opening date returns to the earliest remaining absorbed activity or the report's local day. Protected or confirmed openings, and openings with other reconciling entries, are not changed. See `TestPortfolioOpeningLateActivity`.

## Comparing a brokerage account holding by holding (2026-12-26)

The decisions above stay. This changes what Reconciliation shows, and closes one gap in what decision 5 lets through.

A bank can list one stock in several rows, for example a stock plan grant by grant. Under the split holdings rule such a holding records no report, no opening and no adjustment. Reconciliation read only recorded reports, so an account that holds nothing but such stock showed its cash of zero and said that everything matched.

1. Reconciliation compares every asset of an investment or crypto account on its own line. It takes the newest report of the asset: a recorded one, or the sum of the rows that the bank lists now under [ADR 0031](0031-plaid-holding-links.md) when those are newer. A match belongs to its line. Nothing says that the whole account matches.
2. The sum of rows is computed when the page is read. It is never stored as a report, never appears in Balance history and never offers an adjustment. An older recorded report keeps its own figures and its own adjustment beside it.
3. A stock that vests is compared by what has vested on the report's day, from the evidence in [ADR 0056](0056-vesting-evidence.md). Awards are shown apart, as in Holdings. An opening taken from a single row holds the whole total, so such a ledger has awards in it. They count on the ledger's side until they vest: the ledger should hold the owned units and those awards. How many it holds follows from the openings and adjustments that came from reports and from the awards each report since then has shown. Ordinary entries are never taken for awards. While the vested part is unknown there is no difference to show.
4. A holding without any transaction cannot be compared yet. One whose transactions add up to zero can, and shows zero.
5. An adjustment is offered and accepted only when it brings in owned units alone. Before, confirming a report of 50 units with 35 vested would have added all 50 to the ledger. The account's attention mark follows the same rule.
6. In Balance history, the figure beside an opening is the sum of every entry through the report's day without the opening, so that the report less that sum is the opening. It used to stop at the opening's own date, which is earlier than the entries it precedes. Openings in the ledger were right and do not change.
7. Balance history starts closed. Reports in a row from one source that repeat the same matched balance take one line, which opens to each of them. Openings, adjustments, reviewed entries, open questions and any change keep a line of their own.

See `TestReconciliationShowsHoldingReportedInParts`, `TestReconciliationNeverAddsAwards`, `TestReconciliationKeepsAwardsOfOpening`, `TestStatementBalances_HistoryAddsUp`, `ReconciliationPage.test.tsx` and `acceptance/transactions/reconciliation-holdings.spec.ts`.
