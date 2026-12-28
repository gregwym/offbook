# ADR 0032 · Multiple sources for a ledger entry

Accepted for [#897](https://github.com/gregwym/offbook/issues/897). Bank records and file lines are now in one table ([ADR 0049](0049-source-records.md)).

[ADR 0051](0051-statements-settle-balances.md) replaces the evidence for an opening and the order of undoing in bank, card and loan accounts. [ADR 0052](0052-card-statements-find-repeats.md) adds the entries that a card statement does not list.

## Context

One payment can appear in a manual entry, a Plaid update and several documents. Two purchases can have the same day, merchant and signed amount. A balance can include history that the feed does not supply. Making a feed authoritative or deduplicating by amount and date loses evidence and sometimes loses a purchase. Reversing every posting created by an import also removes entries another source supports.

## Decision

Keep the existing ledger. Identify an occurrence within its account by the native provider identity or a document digest and line. Keep source versions, original extracted fields, the current link and retired choices. Use a digest scoped to the owner and account to find a shared transaction ID. Conflicting details stay unposted. A known identity can replay. Show likely overlaps to the owner. Independent occurrences within a document need separate matches. Unresolved evidence can stay unposted. Keep the provider archive for ordinary feed entries. Preserve the existing consent and staging step for document extraction.

The existing preview compares signed units per account and asset. An explicitly dated report supplies evidence. A position, total or valuation alone creates no movement. Entries from before the report behind an automatic opening come out of that opening: it goes down by their signed net, and starts no later than the first of them ([below](#importing-activity-the-bank-does-not-give-2026-12-27)). An entry the owner marks as missing changes later balances. Do not infer complete history from the earliest visible date.

For a confirmed opening require dated evidence, or a verified complete posted interval and dated close. Apply original closing-day exclusions and compare each affected close in order. Only revise an adjustment the owner identifies as related when its original purpose and previous close can be reproduced. Its replacement equals the report less the proposed ledger without that adjustment. Allow only a reduction toward zero. A reversal of sign or an increased adjustment leaves the group unresolved. Zero retains the row and original receipt. Leave ambiguous groups for review. Keep independent corrections and show residual differences.

Store changes, original coverage and reversals in the import receipt. Recheck the preview under the existing ledger lock before applying the group in one database transaction. Removing a document withdraws only its support. Preserve edited, paired or independently supported activity. Recompute coverage from remaining entries and refuse to overwrite a later decision. Imports without a reliable receipt remain in history.

A historical symbol can be attributed to a current holding within one account. Count its units only in the comparison. Keep the historical asset and original events intact. Use the current holding once in current valuation. Do not turn missing quantities into zero or staking rewards into cash.

## Amendment (#717)

Within one account, a cross-source cash flow occurrence links automatically to a ledger row with the same signed amount, the same day on either `transaction_date` or `posted_date`, and no cash leg. Rows already claimed by the incoming source are excluded: a Plaid arrival cannot claim a row that a current bank record already stands behind, and another line of the same file cannot claim a row another line already matched. Candidates are ranked by shared lowercase alphanumeric description tokens of at least three characters, then by lowest id. When one bank sync delivers several records of the same day and amount, they compete by name for the rows, so the order of delivery does not decide. One-to-one claims let the ledger count per day and signed amount equal the maximum across sources, preserving separate same-day purchases. Pending Plaid rows keep their pending hold, a trade with a cash leg follows [its own rule](#a-trade-that-two-sources-give-2026-12-28), and explicit owner choices (a candidate, a separate occurrence or leaving the row for review) override the automatic link. A candidate the owner chose for one line is never claimed automatically by another line.

[Actual Budget's `reconcileTransactions`](https://github.com/actualbudget/actual) is prior art for linking imported transactions without a per-row prompt. Its ±7-day window is rejected here: monthly statement boundaries can move a payment across months, and repeated daily amounts make a multi-day window ambiguous. Requiring the same day limits automatic links to occurrences the sources agree on.

## Scope of earlier decisions

This decision supersedes only the indicated parts of these records.

- [ADR 0017](0017-event-sourced-quantity.md) for the treatment of imported snapshots.
- [ADR 0019](0019-ai-assisted-statement-import.md) for cross-document identity and withdrawal.
- [ADR 0023](0023-confirm-reconciliation-differences.md) for the correction of a confirmed opening and its proven adjustments.
- [ADR 0028](0028-linked-card-statements.md) for the later review of an existing statement decision.
- [ADR 0030](0030-card-openings.md) for extending an opening with earlier, covered activity.
- [ADR 0031](0031-plaid-holding-links.md) for the handling of ledger-only symbols.

## Verification and recovery

`TestReconcileSources_HTTP` exercises upload, staged commit, provider replay, correction and withdrawal with synthetic data. `TestAutoLinkSources` covers automatic cross-source links in both arrival orders, format overlap and explicit overrides. `TestPlaidSecurityTransfers_ReplayFromRetainedSources` covers account-specific matches. See the [product contract](../product/PRODUCT-CONTRACT.md).

Migration 67 is additive and leaves earlier data in place. Retain the new tables and receipts on rollback. After new evidence is saved, an older image's import undo cannot see shared support. Suspend affected writes until the compatible version is restored.

## Investment automatic openings (#901)

Earlier covered investment activity reduces an automatic holdings opening by its signed net and moves the opening's start back once. Both legs of a trade are verified against fresh booked rows and the original report for their account and asset; a single row cannot borrow another security's trade. An opening without activity uses the report's local calendar day, which is not proof of an activity start. Same-day uncertainty, missing coverage, partial or conflicting reports, confirmations, correction receipts, import protection, withdrawals and adjustments keep the original opening and difference. An old opening keeps its date on replay, upgrade or timezone change; only newly booked eligible history applies the same evidence rule. See `TestPortfolioOpeningLateActivity`.

Withdrawing absorbed investment activity reverses exactly that row's signed contribution to the automatic opening once, restoring the report's positions and valuation unless the opening is protected or another reconciling entry exists. See `TestPortfolioOpeningLateActivity`.

## Amendment (2026-12-24): a matched symbol is valued as the holding it belongs to

The owner's match was read only by the current valuation. Past months and income still looked for a price of the old symbol, which no market lists, and stayed incomplete. The match in `activity_asset_choices` now applies wherever a ledger entry or a past quantity is valued, and it decides which daily closes are saved ([AssetMatchesSQL](../../backend/internal/repository/current_holdings.go)). Entries keep their own asset and quantity, and a fresh bank report of the symbol still takes precedence. This replaces "Count its units only in the comparison" above and, for these matches, the rule of [ADR 0031](0031-plaid-holding-links.md) that choices change current holdings only.

Rejected: a fixed list of old names in the price sources (0.68.1, never deployed). It would repeat for every account a choice that belongs to one, and the quantity under the old name would stay unconfirmed. See `TestPlaidSecurityTransfers_ReplayFromRetainedSources`.

## Importing activity the bank does not give (2026-12-27)

A bank can report trades and leave out deposits. The opening then holds every deposit ever made, dated to the first trade, and past days show too much cash. Offbook took only entries from before that date out of the opening, so a deposit between the first trade and the connection was added on top: the balance was too high by the deposit, and the past stayed as it was.

The amount of an automatic opening is what its first report leaves unexplained. So it speaks for every day before that report, whatever date the opening carries. Each imported entry from before the report's local day comes out of it, on either leg of a trade. The present balance does not move, and each past day follows the entries. This is the rule that late bank activity follows for an opening without activity of its own. It holds for every investment and crypto account and every asset. A bank, card or loan account derives its opening from its statements ([ADR 0051](0051-statements-settle-balances.md)) and needs none of this.

- An entry on the day of the report still asks, because the report can be from before or after it. For a trade that holds when the opening of either side was reported that day. A later entry changes the balance.
- An opening that the owner confirmed, or that a statement proves, keeps its amount.
- A record that waited for the owner and turns out to be an entry of its own follows the same rule, from a file or from the bank. On the day of the report that answer adds it to the balance.
- Undoing an import puts the amounts back and gives the opening the day it had before any import, or that of the earliest entry that remains.
- An asset whose report left nothing unexplained has no opening. An entry that is imported for it shows as a difference.

Openings already in the ledger keep their amount until something is imported. There is no migration. See `TestImport_RedrawsTheDaysBeforeTheConnection`.

## A trade that two sources give (2026-12-28)

A file and a bank connection often list the same trades. Offbook linked matching cash entries by itself and asked about every trade, so an ordinary brokerage export became a list of questions whose answer was always the same.

Two trades in one account are the same trade when the asset, the signed units, the signed cash and the day are the same. They now link one-to-one like cash entries, whichever source comes first. The number of equal trades is the larger of the two sources, so two equal purchases on one day stay two.

- Same asset, units and day with different cash: Offbook asks. A fee can be the reason, or it is another trade. The owner can link the two or keep both.
- Units without cash on one side: these are never linked to a trade.
- An answer from the owner goes before an automatic link, and the preview keeps every link in a folded list where the owner can change it.

The preview first says what the import brings, what it does to today's balances and how many answers are open. It lists only the questions. What Offbook settled is folded. See `TestAutoLinkTrades` and `csv-brokerage-overlap.spec.ts`.

## Lines that are no entry (2026-12-28)

An export often ends with its terms, and those lines were listed in red as rows without a date. A line of a CSV above the first or below the last transaction is a note when it has no date and no number in any column of money, units or balance. Notes are not rows: they are counted apart and folded, with their text. A line that has a number but no date is still shown as skipped, and so is a line of text between two transactions, because it can be a damaged one. When no line of the file can be read, the columns are wrong, and none is a note. See `TestParseCSV_NotesAreNoRows`.
