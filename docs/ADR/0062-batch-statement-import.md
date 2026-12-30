# ADR 0062: Import several statements and save the ones that match together

## Status

Accepted for [#1249](https://github.com/gregwym/offbook/issues/1249). Extends the single-file import pipeline of [ADR 0019](0019-ai-assisted-statement-import.md), [ADR 0032](0032-activity-evidence.md), [ADR 0051](0051-statements-settle-balances.md), [ADR 0052](0052-card-statements-find-repeats.md) and [ADR 0061](0061-loan-model.md). No earlier decision is replaced.

## Context

Importing old monthly statements one at a time meant choosing, sending and saving each file separately. A household with years of mortgage, card and brokerage statements needed dozens of rounds of the same dialog. Each file already has its own import job, preview and commit; what was missing was a way to choose several files, see which ones are safe to save without opening, and save those in one click without weakening the rule that nothing is posted until the owner confirms.

## Decision

**One file is still one import job.** There is no batch table, migration, setting or new import endpoint. Multi-select and drag-and-drop put several files in the same dialog; one click uploads each as an ordinary job to the selected account. Each file keeps its own preview, discard, retry and undo. A reopened dialog lists every active job and every failed job that still has attention set: a failure that was dismissed, retried or expired stays in the import history only, never opens the pending list or changes the dialog.

**The pending list is a view over `GET /imports`.** Each active and failed job view carries a small `summary`: `ready` or `needs_look` with one reason, reading state is `reading`, failed is `failed`; extracted jobs also expose statement date, period, new count, closing balance and currency. `GET /imports` computes the summary from the same deterministic preview it already recomputes without AI; when one statement's preview cannot be worked out, that statement is listed as `needs_look` with the reason and the others are returned normally, while opening it still reports the error. Completed history entries expose the statement date and period from their stored metadata so the list can name a missing month between statements the account already imported and statements still pending. The client sorts statements by statement date, unknown dates last, and shows gap hints above the list; they never block saving.

**Ready has one definition in `internal/service/import_batch.go`.** A preview is Ready only when all four hold:

1. the statement's own numbers prove every row was read: `reconciled` is true **and** `totals_prove_rows` is true. `totals_prove_rows` carries `ingestion.RowsAddUp` (a printed net change, opening plus closing, or money-in/out totals with counts, with no difference) or a loan's matched printed principal paid in the period. A statement that only prints a closing balance, only counts, or only a running balance can be reconciled without proving its rows, so it needs a look with that reason; without any printed check it also needs a look;
2. nothing waits for the owner: no `openDecisions` question (activity, category, asset type, ticker, match, cutoff, blocked opening change or old adjustment), no row that is unreadable, skipped or stuck, and no holding (`positions[].error`) that is unreadable or unmatched;
3. the account suffix and currency do not contradict the selected account;
4. it only adds its own content: no unlisted entry defaulted to stop counting and no old starting-balance adjustment needs an explanation.

Notices the statement totals already cover never make a statement need a look: `source_unverified`, `image_only`, `statement_note`, `repeats_left_out`, `repeats_unchecked`, `loan_payment_missing` and `sold_without_money`. All other notice codes (including `unbalanced`, `account_mismatch`, `currency_mismatch`, page/read completeness, `source_mismatch`, `row_count_mismatch`, `loan_unreadable` and loan payment/principal mismatches) keep the statement waiting for a look; an unreadable loan amount can leave a saved payment missing a field, so it is never a hint. When `reconciled` and `totals_prove_rows` are both true the single preview also hides `source_unverified`, because the amounts are already proven by the printed total. Single preview still allows saving with any notice; the rule only decides what the one-click save includes.

**One-click save still saves one file at a time through the existing commit.** The client takes Ready statements oldest first, fetches each fresh preview from `GET /imports/:id` without asking AI, checks that it is still Ready and commits it with its preview version. A statement that changed stays in the list with its new reason; one failure does not stop the others; already saved statements persist if the dialog closes or the connection drops. Duplicate selected files or files already imported into the account are marked Already imported without creating a job or sending anything to AI. In a batch, CSV files are read on the Offbook server without AI and their upload carries no consent; only PDFs and photos go to the configured AI destination, and the destination text and button say so. If AI settings change while files are still being uploaded, sending stops and the remaining files stay selected for the owner to review the new destination and click again. The result is the same ledger, payments, evidence and undo as importing each statement by hand; backfilling older statements after a newer one was already imported produces the same ledger.

**The account page keeps the same words.** Several waiting statements show as one count that opens the list; one statement says Reading, Ready, needs a look, or Could not be read with its reason. Import history keeps previous imports and their undo.

## Consequences

- No new tables, columns, settings, flags, dependencies or CI changes. The dialog, account page and list share the server's summary instead of each deciding Ready separately.
- `source_unverified` is no longer shown in a single preview when the statement totals prove the rows; the notice remains in the stored extraction and older previews still work.
- The existing `GET /imports` now computes previews for active jobs to produce summaries; it still omits full previews and each preview is recomputed against the current ledger on request. A preview that cannot be worked out only marks that statement `needs_look`; the list is not failed.
- Dismissed, retried and expired failures remain in the import history with retry; they do not count as pending statements or open the pending list.
- Tests cover the Ready rule, hint split, 15 synthetic loan statements saved in one pass (including backfilling after one was imported first and an off-by-12 total), failed/wrong-account rows, card and brokerage statuses, gaps, duplicate selection, settings change mid-send, mid-save failure, list persistence and narrow/desktop layout.
