# Offbook product contract

Use the [vision and delivery order](../ROADMAP.md) and [monthly scenario](DAILY-DRIVER-V1.md) to evaluate a change. Document intended behavior separately from verified coverage.

## Connecting accounts

Choose the institution once in Plaid. Closing Link during a new connection offers manual entry and an explicit investment-only retry. A failed connection offers retry. An import failure after linking retries the same item. For new links, [advance consent](../ops/plaid-production.md#connecting-an-institution) for portfolio and credit data is separate from subscribing or fetching it. Reauthorization remains a separate action on an existing connection.

## Financial invariants
- Transactions, balances, positions, prices and reconciliation adjustments are auditable facts.
- The ledger determines balances except for [current mapped holdings](../ADR/0031-plaid-holding-links.md). A first report may anchor an opening. Later reports reveal differences without changing the ledger. A [linked credit card](../ADR/0028-linked-card-statements.md) needs a verified statement and cutoff. Keep live reports as history and never adjust against them. Only the account owner may [confirm a recomputed adjustment](../ADR/0023-confirm-reconciliation-differences.md).
- Review state, categorization, splitting, visibility, tags and reports must not silently alter account holdings or balances.
- Import retry, account resync and pending-to-posted updates are idempotent and preserve user overrides.
- Transfers, credit-card payments, refunds and trade legs do not double-count spending or net worth.
- Unlinking a transfer clears the selected flow’s link. It also clears the other flow’s link only if that flow still points back. Removing a stale reference leaves an unrelated pair intact. See `TestMCPUnified_TransferActions`.
- Confirming a transfer requires two unpaired flows in different accounts with exactly opposite quantities of the same asset. If two confirmations compete for one entry, the first committed pair stays linked and the other entry stays separate. See `TestTransferMatchingService_CompetingPair` and `TestTransferMatchingService_Confirm_RechecksUnits`.
- In investment activity, expand a buy or sale to see each asset moving in or out. The sign comes from that ledger entry. The bank description can be identical on both sides. See `TransactionsPage.investment.test.tsx`.
- A linked pair represents one reported investment transaction. Plaid's investment transaction ID identifies the record. The Plaid fields available to Offbook expose no shared order key, so separate records remain separate even when their date, price and symbol match. If a provider combines fills before reporting, Offbook cannot recover the individual fills. See the partial fills case in `TestPlaidInvestmentHistory_CombinedAndScheduledSync`.
- Transactions and Plaid sources keep the current filters and ordering when moving by one or more pages, to either end or to a page number. In all accounts and portfolio activity, matching legs of a linked trade share one page slot. Filters still apply to each entry. A holding shows its own leg with the linked leg available for context. See `TransactionsPage.test.tsx`, `PlaidSourceList.test.tsx` and the partial fills case above.
- Missing/stale prices and partial aggregates are explicitly visible; never silently coerce them to $0.
- In household Insights, a balance-only share can show a missing exchange rate for its displayed balance currency. Keep other holdings out of price suggestions unless also shared with detail. The known total stays marked partial until coverage is complete. See [ADR 0008](../ADR/0008-household-aggregation-layer.md) and `InsightsPage.test.tsx`.
- In Accounts → Holdings, expand an asset to see its Plaid quantities and which were counted. The owner can preview and save a match to an existing non-cash asset in that account or restore automatic matching. Each current split or manually assigned holding counts once in balances, allocation and the current net worth point. Differences from recorded quantities remain visible. No matching decision rewrites a trade, opening, correction or closed month. See [ADR 0031](../ADR/0031-plaid-holding-links.md), `TestPlaidInvestmentHistory_FirstOpening` and `AccountActivityPage.test.tsx`.
- For independent quantities under one Plaid security, count the distinct parts in the current view and skip the ledger observation. For unresolved reports such as missing quantities or conflicting currencies, keep the ledger and flag the issue. Linked Institutions points to Accounts. The owner's affected portfolio lists the skipped assets and reasons, with the previous verification time when available. A fresh observation for another holding does not verify the whole portfolio. Other accounts keep their own successful status. Connection failures, reauthorization and transaction import errors retain their existing actions. The next clean snapshot clears the notice. Earlier generic warnings cannot identify individual assets. See `TestPlaidInvestmentHistory_CombinedAndScheduledSync`, `TestHoldingsNotice_Scope` and the account and settings page tests.
- While the first linked portfolio snapshot is pending, show the known subtotal as partial in the overview and current trend month. Apply this only where the balance is visible. A confirmed empty portfolio contributes zero even if the next sync fails. Keep the connection error visible. See [ADR 0023](../ADR/0023-confirm-reconciliation-differences.md#first-empty-portfolio-749). Leave earlier months and unknown history alone. See `TestBrokerageSyncReportsMissingHoldingsAndRecovery`, `TestNetWorthPendingPortfolio` and `TestMCPReports_MemberBooks`.
- Monetary calculations use exact decimal arithmetic.
- Simplify household UX over time, but preserve current ownership checks and PII isolation until a tested migration is implemented.
- Use **synthetic data and Plaid Sandbox only** for development and QA.

## Evidence

Describe the task, expected results, privacy and financial impact, recovery and tests in the issue and PR. For commercial product comparisons record the URL, observation date, visible behavior and confidence in the [reference matrix](MONARCH-BEHAVIOR-MATRIX.md). Mark anything unobserved as unverified. Never infer internal design from a screenshot. Keep credentials and personal information private.

Follow [PR and release checks](../dev/agent-communication-protocol.md). Changes to sharing semantics require an approved design and privacy tests.
