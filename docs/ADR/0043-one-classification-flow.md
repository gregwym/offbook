# ADR 0043: One classification flow

## Status

Accepted. Supersedes ADRs [0022](0022-ai-transaction-categorization.md), [0034](0034-transaction-organization.md), [0035](0035-category-patterns.md) and [0040](0040-organize-review-merchant-decisions.md). Which model answers is still set by [ADR 0037](0037-global-ai-use-cases.md), undoing a run by [ADR 0050](0050-one-undo.md), and changes to the categories, tags and rules are suggested by [ADR 0054](0054-periodic-improvements.md).

## Context

Classification had grown two engines: a queue for new transactions and a job for an analysis the owner starts. Each had its own grouping, evidence rules, payload, cache, retry and confidence checks, plus corrections for single merchants and banks. A suggestion carried a digest of everything it was based on, so any change made saved choices or answers stale, and refused them on apply.

## Decision

**One flow, two triggers** (`internal/service/organize`). Transactions start it by themselves, whatever their date: what counts is whether anything but the bank has filed them. The owner starts it from Organize, for what has no answer yet or for everything again. Both use the same steps; they differ only in who confirms the result.

1. **Group.** Transactions of one account with the same merchant, name, direction and bank category are one question. Numbers in the name, such as order references, do not count. Trades are not asked about: they [file themselves](0047-investment-categories.md).
2. **Decide.** The first source that has an answer wins: what the owner chose by hand, a rule, how the owner filed the same merchant before, proof that money only moved between the owner's accounts, a bank category that is sure and specific, the model. Only questions that reach the last step are sent.
3. **Answer.** Answers are stored per question in `classification_answers`, each belonging to a run in `classification_runs`. An answer is found again by its question, so it serves every later repeat. It belongs to the model that gave it and to the owner's preferences at the time: another model, or other preferences, is asked again. A changed rule, category or choice needs no invalidation, because the earlier steps run again every time.
4. **Show or save.** Organize merges questions about the same payee, purpose and direction into one row, unless their suggestions differ. For rows from a file or a bank connection it compares the [readable name](0058-csv-display-names.md), which no other step reads. An automatic run saves only suggestions that are ready: a rule, a consistent history, a proven transfer, a bank category the bank is highly confident about, or a model answer at or above `AI_CATEGORIZE_CONFIDENCE_THRESHOLD`, always for an existing category. It also replaces a category that only the bank gave. Each save has a receipt.

**The owner's choice comes before the bank's transfer.** Banks file payments to people, redeemed points and cash as transfers. While that came first, choosing a category for such a merchant taught nothing, and the next payment left spending again.

**The same merchant** is the same name without references and numbers, except the end of an account number, in one direction, currency and bank category. What a payment app reports as the merchant is the app, so for a transfer the rest of the name counts too. A choice in the same account comes first. An account that is new to the merchant uses what the owner chose elsewhere, if they always chose the same. Two different choices settle nothing.

**A choice reaches the whole merchant.** `service.FollowChoices` files the merchant's other transactions in the database transaction and receipt of the choice itself, so one undo takes back both. Transactions, a bulk edit, Organize and an assistant all end there. It leaves what the owner or a rule filed, and what the owner took back from an automatic run.

**A transfer is proven** when the opposite amount is in another of the owner's accounts within five days, at least one side is known as a transfer, and nothing says what the other was for. Each entry proves one other, the closest. Hidden accounts count as proof and are not changed. Such a pair is never sent to the model. Neither is a card repayment.

**The bank can be too vague** to settle it: any other transfer, general merchandise and every "other" category. The bank's category is stored on arrival, so reports work without a model, and the model looks at it once. Its confident answer is saved, also from Transfer to spending or the other way. Without one a transfer becomes a `guess`, because it would be missing from every report if it is wrong. A vague kind of spending stays.

**Arriving transactions use the same rules.** `Filer` (`internal/service/filing.go`) holds the steps that need no model and no comparison between transactions: a rule, the owner's history and the bank categories it is sure of. Bank sync, statement import and Organize all call it, so the source of a transaction never changes how it is filed.

**No review state.** What still needs the owner follows from the category: a transaction without one, or one with a `guess`. A guess is a bank category that neither the bank nor the model is sure of, or an entry that came back from the bank after the owner deleted it. Only these are open questions, and the Transactions page shows their number on the Organize button, together with the improvements that wait. Anything the owner chose, by hand or by rule, including leaving it uncategorized, is settled and never asked again, also not when everything is analyzed again.

**The owner's decision is final.** Apply takes `{transactions, category | new category | keep}` and never compares it with the suggestion. It refuses only what cannot be written, such as a category that is gone, names it, and saves the rest as one run that [can be undone](0050-one-undo.md). The browser keeps unfinished choices per transaction, so they survive reloads, failures and different grouping.

**Runs on the server.** A run can be paused, continued and discarded, and continues after a restart. A temporary provider error is retried after half an hour, a refused key or an empty account after a day. `AI_CATEGORIZE_DAILY_BUDGET` limits automatic requests only. What the ledger itself can tell is saved also while the budget is used up or the provider fails. The questions left are found again from the ledger, so none is lost or asked twice.

**What is sent** is the merchant and up to three descriptions, amounts and dates, with digits that could identify someone removed; the direction, the bank's own category, the institution and type of account, how similar transactions were filed, and the list of categories. Account numbers, balances, contact details and record ids are not.

**What the model is told.** A fixed set of rules says what the tables mean and how to decide: work out what the money was for, follow the owner's earlier choices, then the closest listed category, and suggest a new one only when none fits. The owner adds their own preferences in plain words, such as "Costco is always Groceries". They are saved once in `user_settings`, come before the fixed rules, and go with every request, automatic ones included. Organize shows the fixed rules in full. There is no per-run prompt: an edited copy of the rules helped one run and was gone for the next transaction.

Transfer is among the categories the model may choose, and a confident answer is saved like any other. It used to wait for the owner unless the bank agreed. In a household where nobody opens Organize, that left reports wrong for longer than a wrong answer would, and a wrong one can be undone. Investment buys and sells are not: those file themselves.

**Categories.** The model may name a category that is missing. Equal names become one proposal, and an administrator confirms it before it is created. A full analysis also suggests renaming, moving or merging existing categories. They are listed with the [other improvements](0054-periodic-improvements.md), and a dismissed one stays away (`TestDismissedCategoryChangeIsGone`).

## Alternatives

- *A shared library under two engines.* The differences were in the engines, not the helpers.
- *Keep the digests.* They protected against a rare race by losing the owner's work.
- *A reviewed mark per transaction.* It asked the owner to confirm what was already clear, and a category alone says as much.
- *Store unfinished choices on the server.* One person decides in one browser.

## Consequences

Automatic classification of a ledger that was there before covers it once: with many merchants it takes as many days as the budget needs.

A new source of evidence is one more step in `filing.go`, or in `organize/decide.go` when it needs a model. A new provider needs `ai.complete`, not a classifier.

Migration 82 removes the previous queue, jobs and cached answers. Categories, rules and undo history are untouched; merchants without a category can be analyzed again. Migration 88 replaces the prompt of a run with the saved preferences. Migration 91 removes the reviewed marks: entries still waiting with a bank category become guesses, and a rule that did nothing but mark entries is deleted. An entry of an import that the owner had marked still stays when that import is undone.

See `internal/service/organize/*_test.go`, `frontend/src/components/organize` and `acceptance/transactions/organize.spec.ts`.
