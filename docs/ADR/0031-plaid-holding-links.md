# ADR 0031 · Plaid holding matches within an account

Accepted for [#832](https://github.com/gregwym/offbook/issues/832). This changes current valuation in [ADR 0017](0017-event-sourced-quantity.md) and decision 1 and split reports in [ADR 0023](0023-confirm-reconciliation-differences.md). Their rules for postings, evidence of closure and historical balances remain in effect.

## Why the match belongs to the account

A [Plaid holding](https://plaid.com/docs/api/products/investments/#investmentsholdingsget) identifies an account and a security. Several quantities can share both. Neither order nor quantity identifies a persistent part. A ledger position has just one quantity per account and asset. Transaction originals cannot describe a holdings response. Two owners can receive the same reports and choose different destinations.

## Decision

Keep one link per local account and provider security in the existing sync transaction. Track the active connection, source name and symbol, candidate asset, ambiguity, optional owner selection and latest report time and quantities. An omitted source loses its current quantities but retains its choice. An omitted account keeps its last snapshot. Ignore older responses for the links. There is no backfill.

Resolve the normal candidate through the account's existing link for the provider security ID first, so a changed ticker, currency or type keeps the same asset; a security this account has not seen before falls back to the existing symbol and asset kind lookup. A holding's price uses the holding row's currency, then the security's, then USD. Separate securities sharing a candidate need a common ISIN or CUSIP, compatible type and currency and portfolio coverage for automatic grouping. Otherwise show them separately for review. The owner can preview a different existing non-cash asset, change the choice or restore automatic matching. Save only against the displayed account, report and previous choice. Sync leaves owner choices alone.

Within one report and security, retain all quantities for display. Count exact repeats once. Recognize a total when both its quantity and value equal the remaining distinct components combined. Sum other distinct parts. That total test is a heuristic confined to one security. Do not infer staking, rewards or links across symbols. Missing quantities and mixed currencies cannot produce a reliable sum. Use the existing price path with the combined reported value per unit when available.

Aggregate by destination after deduplication. A confirmed zero replaces the matched balance even when the ledger still holds shares. A missing quantity cannot do so. Replace the affected ledger quantities once for current valuation, including the open month in personal and shared trends. Display the difference from the destination ledger for review. Keep the existing cash, ordinary single-report and missing-price behavior. Owner choices never enter the transaction resolver. The ledger still determines closed months, reconciliation, corrections and first openings. Treating a split as an opening would change earlier months. A global symbol alias would change other accounts.

## Verification and recovery

See `TestGroupHoldings`, `TestHoldingIdentity`, `TestPlaidInvestmentHistory_CombinedAndScheduledSync`, `TestPlaidInvestmentHistory_FirstOpening` and `AccountActivityPage.test.tsx`. Production details require a subsequent routine report. The earlier image ignores the new table.

[ADR 0032](0032-activity-evidence.md) supersedes this decision for the handling of ledger-only symbols, which since 2026-12-24 also value closed months.
