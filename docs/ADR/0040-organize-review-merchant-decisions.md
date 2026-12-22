# ADR 0040 · Organize Review merges merchant decisions and redesigns the review table

Accepted for [#939](https://github.com/gregwym/offbook/issues/939). Supersedes the Review display-grouping, read-only category-suggestion and category-creation reason-list parts of [ADR 0035](0035-category-patterns.md), specifically the same-merchant separation and **AI would change existing categories** list described under #930/#932/#939/#976/#977/#1031 and the read-only suggestion presentation under #977 batch 9. Inference inputs, cache keys, thresholds, rules and automatic classification are unchanged.

## Context

Review built display groups from account, direction, bank description spelling, pending state and trusted bank purpose. The same merchant with the same suggested result therefore asked the owner to confirm it many times, especially for investment trade rows named only by direction. The review rows also showed only a short title and hid transaction detail behind a source summary, while the category picker showed leaf names that looked contradictory to full paths. Category structure suggestions were presented as multiline cards with no action.

## Decision

* Backend preview and apply share one final display merge after review-only groups are added. Its key is the normalized merchant name (case and leading/trailing spaces trimmed; investment trade-pair purposes keep their existing broker quantity/price normalization) plus the result fields: target category id and name (names repeat under different parents), parent, new parent, create, review, review-only, no suggestion, mark-only and tag-change. Account, direction, description spelling, pending state and original category are deliberately excluded. Empty or unidentified names never merge. Merged groups append rows and accumulate count, unreviewed count, amounts, evidence, key digest, skipped OR, `confidence` minimum, `conflict` (same merchant with more than one display group), and `from_mixed`/`can_keep` (Keep survives only when every member shares one original category and all allowed Keep). The previous trusted-bank decision merge and ordinary investment pair merge are removed.
* Preview (`dry_run`) groups include `transactions` with id, date, display name, bank description, amount, currency, account id and current category id, taken from the same transaction fields as the Transactions page. Apply accepts `excluded: [transaction_id]`; excluded rows are not categorized or marked reviewed, and ids outside selected groups return `ORGANIZE_SELECTION_INVALID`.
* The Review step is one merchant table (checkbox, merchant with date range, count, total, accounts, full-path category with original crossed out and editable suggestion, confidence/evidence and a one-sentence reason with the full text in `title`). Rows with `conflict` or reasons naming another merchant are checked off by default and called out; rows sort risky/needs-choice first, existing-category changes next, ready last. Expansion shows the Transactions-page columns (Date, Name, Bank description, Amount, Account, Category), first 10 rows with Show all, and per-row inclusion checkboxes that feed `excluded`. Narrow screens render the table as cards and details as two-line rows.
* Category structure suggestions are one interactive line each with Dismiss and, for administrators, Apply. Apply calls the existing `PATCH /categories/:id` (rename/move) or `DELETE /categories/:id?replace_with=` (merge), then reruns the preview while preserving picks, choices, drafts and row exclusions. A rename, move or merge changes group keys, so these are restored by the transactions in each row. When a checked and an unchecked row become one, the row stays checked and the previously unchecked transactions are excluded; when joined rows had different manual categories, the row is unchecked and the owner chooses again. Dismiss is local to the open dialog. New-category cards show only the first reason's first sentence and one line of involved merchant names with counts.

## Owner decisions are final

Added for [#1042](https://github.com/gregwym/offbook/issues/1042), after one refused group discarded a whole session of choices.

* A submitted category always applies. Apply no longer compares it with the suggestion, confidence, bank label, pending state or how reports treat the row. Automatic classification keeps its own evidence rules because nobody confirms those writes.
* Every group accepts a category except splits (`mark_only`), whose parts carry their own.
* Apply works group by group. It refuses only what cannot be written: a category that no longer exists or is not the owner's, a new category the user may not create, or transactions that are gone. The rest is saved in one undoable run and the response lists `refused: [{key, merchant, reason}]`. If nothing can be saved the status is 422 `ORGANIZE_SELECTION_INVALID` with the same list.
* The browser keeps picks, choices, new-category edits and exclusions per user in `localStorage`, holding transaction ids and category names only. They are matched to each new preview by transaction id, so a changed group key does not lose them. Applying a group clears its choice; Discard asks first and clears them all.

Storing drafts on the server was rejected: one person decides in one browser, and a table, API and cleanup would add nothing they can see.

## Alternatives

* Keep merging only trusted bank purposes and investment pairs. Rejected because the same merchant and decision still repeated across accounts, directions, descriptions and pending rows.
* Merge by raw merchant text only after formatting rows client-side. Rejected because preview and apply keys must agree on the server, and stale-preview, exclusion and skip validation need the full membership.
* Make category structure suggestions read-only. Rejected because owners could not act on them from Organize.

## Consequences

* Owners confirm one decision per merchant and result; different targets for one merchant stay separate and are marked conflicting. Older tests asserting display separation by account, description, pending state or original category were updated to the merged expectations.
* Unchecking a transaction inside a merged group narrows the applied result without changing the group key; the full group remains valid for stale checks.
* Model tasks, cache keys, prompts and automatic classification remain per inference purpose.

## Evidence

See `TestOrganizeMergesSameMerchantDecision`, `TestOrganizeMergesInvestmentTradesByNameAndTarget`, `TestOrganizeKeepsDifferentTargetsSeparate`, `TestOrganizeMergedGroupSameKeyInReanalyzePass`, `TestOrganizeMergedSkippedMemberIsNotSelectedByDefault`, `TestOrganizeMergedFromMixedClearsKeep`, `TestOrganizeExcludedTransactionsUnchanged`, `TestOrganizeSameNamedTargetsStaySeparate`, `TestOrganizeRenamedTargetKeepsTransactions`, `organization.carry.test.ts`, `OrganizeTransactions.review.test.tsx` and `OrganizationPreview.test.tsx`.
