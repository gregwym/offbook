# ADR 0062: Import several statements and save the ones that match together

## Status

Accepted for [#1249](https://github.com/gregwym/offbook/issues/1249). Extends the single-file import pipeline of [ADR 0019](0019-ai-assisted-statement-import.md), [ADR 0032](0032-activity-evidence.md), [ADR 0051](0051-statements-settle-balances.md), [ADR 0052](0052-card-statements-find-repeats.md) and [ADR 0061](0061-loan-model.md). No earlier decision is replaced.

## Context

Importing old monthly statements one at a time meant choosing, sending and saving each file separately. A household with years of mortgage, card and brokerage statements needed dozens of rounds of the same dialog. Each file already has its own import job, preview and commit; what was missing was a way to choose several files, see which ones are safe to save without opening, and save those in one click without weakening the rule that nothing is posted until the owner confirms.

## Decision

**One file is still one import job.** There is no batch table, migration, setting or new import endpoint. Multi-select and drag-and-drop put several files in the same dialog; one click uploads each as an ordinary job to the selected account. Each file keeps its own preview, discard, retry and undo, and a reopened dialog lists every waiting or failed job the account already has.

**The pending list is a view over `GET /imports`.** Each active and failed job view carries a small `summary`: `ready` or `needs_look` with one reason, reading state is `reading`, failed is `failed`; extracted jobs also expose statement date, period, new count, closing balance and currency. `GET /imports` computes the summary from the same deterministic preview it already recomputes without AI. Completed history entries expose the statement date and period from their stored metadata so the list can name a missing month between statements the account already imported and statements still pending. The client sorts statements by statement date, unknown dates last, and shows gap hints above the list; they never block saving.

**Ready has one definition in `internal/service/import_batch.go`.** A preview is Ready only when all four hold:

1. the statement's own numbers prove every row was read: `reconciled` is true, meaning rows match printed totals, or opening plus changes equals closing; without a printed check it needs a look with that reason;
2. nothing waits for the owner: no `openDecisions` question (activity, category, asset type, ticker, match, cutoff, blocked opening change or old adjustment) and no row that is unreadable, skipped or stuck;
3. the account suffix and currency do not contradict the selected account;
4. it only adds its own content: no unlisted entry defaulted to stop counting and no old starting-balance adjustment needs an explanation.

Notices the statement totals already cover never make a statement need a look: `source_unverified`, `image_only`, `statement_note`, `repeats_left_out`, `repeats_unchecked`, `loan_unreadable` and `loan_payment_missing`. All other notice codes (including `unbalanced`, `account_mismatch`, `currency_mismatch`, page/read completeness, `source_mismatch`, `row_count_mismatch` and loan payment/principal mismatches) keep the statement waiting for a look. When `reconciled` is true the single preview also hides `source_unverified`, because the amounts are already proven by the printed total. Single preview still allows saving with any notice; the rule only decides what the one-click save includes.

**One-click save still saves one file at a time through the existing commit.** The client takes Ready statements oldest first, fetches each fresh preview from `GET /imports/:id` without asking AI, checks that it is still Ready and commits it with its preview version. A statement that changed stays in the list with its new reason; one failure does not stop the others; already saved statements persist if the dialog closes or the connection drops. Duplicate selected files or files already imported into the account are marked Already imported without creating a job or sending anything to AI. If AI settings change while files are still being uploaded, sending stops and the remaining files stay selected for the owner to review the new destination and click again. The result is the same ledger, payments, evidence and undo as importing each statement by hand; backfilling older statements after a newer one was already imported produces the same ledger.

**The account page keeps the same words.** Several waiting statements show as one count that opens the list; one statement says Reading, Ready, needs a look, or Could not be read with its reason. Import history keeps previous imports and their undo.

## Consequences

- No new tables, columns, settings, flags, dependencies or CI changes. The dialog, account page and list share the server's summary instead of each deciding Ready separately.
- `source_unverified` is no longer shown in a single preview when the statement totals prove the rows; the notice remains in the stored extraction and older previews still work.
- The existing `GET /imports` now computes previews for active jobs to produce summaries; it still omits full previews and each preview is recomputed against the current ledger on request.
- Tests cover the Ready rule, hint split, 15 synthetic loan statements saved in one pass (including backfilling after one was imported first and an off-by-12 total), failed/wrong-account rows, card and brokerage statuses, gaps, duplicate selection, settings change mid-send, mid-save failure, list persistence and narrow/desktop layout.
