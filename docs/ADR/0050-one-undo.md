# ADR 0050: One undo

## Status

Accepted for [#1077](https://github.com/gregwym/offbook/issues/1077). Extends the change path of [ADR 0042](0042-one-change-path.md) to the web app, and replaces the undo of rules and Organize runs in [ADR 0043](0043-one-classification-flow.md).

## Context

What an assistant changed was kept in `change_receipts` and `record_changes`, written by a database trigger. Rules, Organize and automatic filing kept their own list of changed entries in `rule_apply_runs` and `rule_apply_changes`, with their own undo. A bulk edit kept nothing: the server returned the earlier values and the browser sent them back to undo it. Three lists of the same facts, three endpoints and three sets of rules about what counts as changed since.

## Decision

**Every large change leaves a receipt, and so does choosing the category of one transaction, because other transactions from the merchant can follow it.** Its `origin` says what made it: an assistant, a bulk edit, the owner's rules, Organize or automatic filing. The trigger writes the rows, before and after. `repository.OpenReceipt` starts one inside the transaction that makes the change and `CloseReceipt` ends it. An action that changed nothing leaves none. One that only changed the category list or tags leaves one too, but is not listed as a run.

**One endpoint undoes it**: `POST /changes/:id/undo`. An action returns the `receipt_id` to send there. `GET /changes/runs` lists the last run the owner started, the last automatic one and the last bulk edit, for the Rules page.

**What changed since stays.** An action over many entries is undone for every entry that is still as it left it, and says how many it kept. The edits of an assistant belong together, so one that changed since still stops that undo. An undo is itself a receipt. Undoing twice gives the same answer.

**A category that was replaced is followed.** When the owner merges a category into another one, `categories.replaced_by` says which. An undo that would bring back the old one uses the new one. A merge applied from a [suggestion](0054-periodic-improvements.md) can itself be undone, which brings the category back first.

**Undoing an import stays separate.** It also has to restore balance reports and starting dates, and to say which other statement must be undone first.

## Alternatives

- *Keep the earlier values in the browser.* A reload loses them, and the server has to trust what comes back.
- *Stop when any entry changed since, for every action.* One entry edited later would make a run over hundreds impossible to undo.

## Consequences

A new action over many entries gets its undo by opening a receipt.

Migration 93 moves the saved runs and what they changed into receipts, so runs from before it can still be undone. No entry, amount or category changes. The earlier values a browser holds for a bulk edit made just before the upgrade no longer work.

See `internal/service/records/records_test.go`, `TestMigration000093_RunsCanStillBeUndone` and `acceptance/transactions/bulk-edit.spec.ts`.
