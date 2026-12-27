# ADR 0059: A hidden account keeps syncing and is left out in the shared scope

## Status

Accepted. Extends [ADR 0044](0044-one-book.md): a book now covers the accounts its owner has not hidden.

## Context

An owner wants an account out of sight without disconnecting its bank: excluded from every view and feature, still synced, and complete when it comes back. `accounts.is_active` already existed, but it did something else. It stopped parts of the sync, and most reports counted the account anyway.

More than a hundred queries read accounts, transactions, holdings or balances. A condition added to each page or report would be forgotten in the next one.

## Decision

**`is_active = false` means hidden, and only the owner sets it.** Syncing, reconnecting and importing never read it to decide what to store and never change it. There is no other field, setting or migration.

**The scope decides, not the page.** `repository.AccountSet` has two forms for an owner:

- `ShownAccounts(userID)` is what a person or the AI may read. `PersonalBook` uses it, and a household leaves hidden accounts out of its shares, so every report follows.
- `AccountsWithHidden(userID)` is for what keeps the ledger right: syncing, matching, duplicates, reconciliation writes, undo and rules applied to all transactions.

A single account follows the same split: `GetByID` does not find a hidden one, and `GetWithHidden` does. The frontend filters nothing.

**Nothing about a hidden account is stored in a figure.** Every total is worked out from the accounts that are shown, past months too, so hiding and showing need no recalculation.

**A few places do speak of it**, listed in the [product contract](../product/PRODUCT-CONTRACT.md#hiding-an-account). They are the way back, the state of a bank connection, the history of changes, and the counts of what an action will really change.

## Alternatives

- *Filter in the pages.* Each new page, MCP view and AI request could forget it.
- *A database view of shown accounts.* It hides the choice from the reader of a query. Writes need the opposite set and would have to know to avoid the view.
- *Stop syncing and fetch the gap later.* Banks give limited history, and entries they withdraw meanwhile would be lost.

## Consequences

Whoever adds a read picks a scope by name. A test takes every route and MCP view from the running app and compares a book that hides two accounts with the same book without them. A read that is not in its table fails.

An older release treats such an account as it did before: it is listed and counted again, and parts of its sync stop until it is active.

See `TestHiddenAccount_ReadsAsIfItNeverExisted`, `TestHiddenAccount_EveryReadIsClassified`, `TestHiddenAccount_SyncsLikeAnyOther`, `TestHiddenAccountIsNotClassified` and `acceptance/transactions/hidden-account.spec.ts`.
