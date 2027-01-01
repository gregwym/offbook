# ADR 0054: Suggested improvements come by themselves

## Status

Accepted for [#816](https://github.com/gregwym/offbook/issues/816). Extends [ADR 0043](0043-one-classification-flow.md), and replaces how it suggests and dismisses category changes. Undo follows [ADR 0050](0050-one-undo.md).

## Context

Transactions are filed without a review, so nobody goes through them one by one any more. What that leaves behind is only visible across many entries: one shop in two categories, the same correction made again and again, two categories that mean the same. Organize could suggest changes to the category list, but only after the owner started a full analysis, and each came without its effect. Two suggestions could contradict each other.

## Decision

**One list, where questions already are.** Improvements to categories, tags and rules are the first step of Organize. Each is one line that says what changes, why, how many transactions, and what it does to the spending report and the budgets. It opens to its transactions and is applied or dismissed as a whole. The number on the Organize button includes them. Without any, nothing is shown.

**The ledger is the evidence.** Each kind has a fixed reason (`internal/service/organize/improve_*.go`):

| Suggestion | Reason |
|---|---|
| File a merchant under one category | The owner chose that category for the merchant at least twice and no other, or at least four fifths of at least four entries are in it. Only entries of a kind the bank also reports there |
| Add a rule | The owner made the same choice by hand at least 3 times, on 3 days, for more than one bank category. Offbook repeats a choice within one bank category by itself ([ADR 0043](0043-one-classification-flow.md)). The rule must reach no other merchant |
| Merge or remove a category | Two have the same name, a category the owner made has at most 2 entries after 90 days, or the model finds two that mean the same |
| Merge or remove a tag | Two spellings of one, or at most 2 entries and none for a year |

**The model is asked only what the ledger cannot tell**: which category names mean the same. That is one request, with the names and how they are used, and only after the list changed. It needs a model for categorization and `AI_CATEGORIZE_DAILY_BUDGET` above 0. Without either, the rest still works.

**Once a week.** The job looks in daily and works for everyone whose last look was a week ago; the time of the look is stored, so a restart does not bring it forward. The bank syncs hourly, but a habit takes weeks to show, and a daily list would be the review that was removed. At most 5 wait at a time. Those that wait stay on the list before new ones join.

**Check the preview again before applying.** `suggestion_reviews` keeps which suggestions were offered and which were dismissed. What they say is worked out from the ledger every time it is shown, and again when one is applied. The client sends the version of the preview it showed. If the direction, entries or impact changed, Offbook refreshes the preview without applying it. Budget changes include shared limits even when the owner has no entries in a category. Merging a budget into a target without one also shows the target's existing spending moving from the budget that covered it.

**A dismissal lasts** until at least twice as many entries, and 3 more, speak for the suggestion.

**Nothing contradicts anything else.** A category is in one suggestion at a time. What files entries into a category that would go, or asks about a merchant with an open question, waits until the other is settled.

**The owner's choices stay.** Applying never moves an entry the owner chose a category for, by hand or by rule, except when the category itself is merged. Transfers, trades, split entries and amounts are never touched. Everyone shares the categories, so only an administrator gets suggestions about them. Tags, merchants and rules are each owner's own.

**Every one can be undone**, with the receipt that the other changes use. For that, a merged category keeps its bank categories and cached classification answers: reading them follows `replaced_by` to the category that took over, instead of rewriting them, and undoing the merge gives them back.

## Alternatives

- *Show them on the page itself.* It takes space from the transactions, and there would be two places for the same kind of question.
- *Apply the clear ones automatically.* A category list and rules are how the owner thinks about money. A wrong merge changes every past report.
- *Store the suggestions.* They would be out of date after the next sync, and would have to be checked against the ledger anyway.
- *Let the model find everything.* It costs a request over the whole ledger every time, and its reasons cannot be checked. Counting can.

## Consequences

A new kind of suggestion needs a reason that can be counted, what it changes, and nothing else: the list, the dismissal and the undo are shared.

Migration 96 adds `suggestion_reviews` and changes no data.

See `internal/service/organize/improvements_test.go` and `acceptance/transactions/organize.spec.ts`.
