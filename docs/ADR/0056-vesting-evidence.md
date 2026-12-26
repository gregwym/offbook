# ADR 0056: Vesting evidence is separate from the ledger

## Status

Accepted for #878. It adds to [ADR 0017](0017-event-sourced-quantity.md) and does not rewrite open entries, trades, balances or positions.

## Context

A Plaid investments holding can report `vested_quantity` and `vested_value` next to the total quantity. An unvested award is part of the reported holding, but it is not owned yet: it does not add to net worth, allocation, investment gain or the reportable holdings value. The bank can omit the fields, report null, report explicit zero, report a value without a share count, disagree between overlapping rows, or only report them for a stock plan account.

## Decision

**The raw total stays in the ledger.** Positions, observation rows, settlements and trades keep the reported total quantity and no historical row is edited. A separate append-only `holding_vesting_evidence` table records each known split by the instant it was learned, for one account and reported asset, with the reported total, vested/unvested/known-unknown units and vested value. `holding_vesting_accounts` remembers stock plan identity learned from Plaid's `stock plan` subtype or an existing Shareworks institution identity, never an account name.

**Only reported facts become evidence.** Grouping happens by connection, account and security. Exact duplicate rows are excluded, overlapping total rows are checked against their parts, and rows with different vesting fields are not merged just because their price and quantity match. The group carries each part's evidence, and mapped securities merge their counts under the same account only after the existing own-asset resolution. No rule infers vesting from row order, a ticker, cost, a total difference or an account balance coincidence. Ordinary holdings without the fields are unchanged. Explicit zero is a known split; null/missing fields or a stock plan holding without a state is unknown, never zero or fully unvested. A stock plan account treats only equity assets as vesting-bearing so cash and ordinary cash equivalents keep counting normally.

**Valuation counts the vested part.** A shared helper reads the latest evidence at or before the instant, matches its reported total to the holding total, and returns only the known vested units. Unknown units are left out and mark the holding Partial; if a current report is missing, the last confirmed vested part for the same total stays counted as a lower bound, not as newly unvested or fully owned. A report that omits vesting for a previously tracked holding records that missing state in the same way for valuation and for the reported-holdings detail. A past day is evaluated only with evidence known by then. The same counted quantity is used by account responses, allocation, summary net worth, historical net worth, portfolio history/holdings, cost availability and MCP reads.

**Evidence covers the same reports as the quantity.** Evidence is stored under the asset the bank reported, like the ledger, never under a manually chosen one. Closed days read the ledger, so each asset uses its own evidence. The current holding of a matched asset adds up the reports mapped to it, so each report is split by its own evidence before they add up. Choosing or undoing a match therefore never changes a closed day. Each reported source also keeps the last complete split it confirmed. While its reports omit vesting and its quantity is unchanged, it counts its own confirmed units, whichever asset it maps to, and the detail shows its own last confirmed units. The evidence of an asset adds up its sources in the same way, so securities that share one asset count the same together and matched apart.

**Vesting is coverage, not gain.** In the portfolio replay, a change in counted units from new evidence enters as coverage (`other` net deposits) at that day's price when it is not already explained by a recorded ledger entry. A recorded trade keeps its actual proceeds, so a sale price different from the close stays in gain; a recorded trade or transfer is not counted twice. Subsequent price changes apply to the counted units. A partial holding's cost is unknown unless the whole quantity is confirmed vested, because the reported cost belongs to the total.

**Equity plan statements are another reported source.** A local Account Summary can print a `Summary of Share Units (RSU)` table. Its grant `Share Units Outstanding` sum becomes a `holding_vesting_evidence` row with `source = statement`, dated the statement period end, holding the vested total the statement prints and the unvested outstanding sum. A printed zero is a known split; no table writes no evidence. Options are mentioned in the preview and never counted. On a holding total equal to vested plus unvested only the vested units count; on a total equal to vested all of it counts and the unvested units stay listed separately. A total matching neither keeps the ordinary valuation and explains the statement date and both printed numbers. A newer complete bank report wins; a bank report that omits vesting fields is not newer evidence and does not hide a statement split. Both the closed-day ledger path and the current mapped-holding path read statement evidence, stored under the reported asset, so remapping a source changes only current holdings. Undoing the import removes the evidence it wrote and leaves any earlier statement's evidence; importing the same file again restores it.

**Existing details show the split.** The holdings page and its existing reported-holdings detail show vested, unvested, unknown and partial/missing states, including an all-unvested source with zero counted value, and distinguish the last confirmed evidence from a missing current report. No new page is added. Household balance-only sharing continues to expose only the derived value.

## Alternatives

- *Lower the position quantity when an award is unvested.* That rewrites the bank's reported quantity, changes reconciliation and loses the unvested evidence.
- *Store one vesting percentage per asset.* It guesses past and mixed-lot states and breaks explicit zero, cross-account and conflicting reports.
- *Count vested value without a quantity as shares.* A value with no unit count cannot be priced or attributed to later price changes.

## Consequences

Before the next normal holdings sync after upgrade, an old connection has no evidence yet; it gets evidence on that sync without reconnecting, and its old ledger remains untouched. Unknown or missing evidence can make a report Partial until the bank supplies it. Tests use synthetic data and do not claim real production fields are confirmed.

See `TestHoldingsVestingSource`, `TestVestingSourceSync`, `TestVestingSyncMissingFields`, `TestVestingManualMappingUsesSourceEvidence`, `TestVestingMappingKeepsClosedDays`, `TestVestingLotsOfOneAsset`, `TestVestingNetWorth`, `TestPortfolioVesting`, `TestVestingVisibility`, `TestVestingVisibilityMCP`, `TestStatementVestingEvidence` and `TestStatementVestingVisibilityMCP`.
