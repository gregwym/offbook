# ADR 0047: Investment activity has fixed categories

## Status

Accepted for [#939](https://github.com/gregwym/offbook/issues/939). Extends [ADR 0036](0036-transfers-by-category.md), [ADR 0038](0038-shared-category-catalog.md) and [ADR 0043](0043-one-classification-flow.md).

## Context

A buy or a sell needs no judgment: the ledger already knows what it is. It had no category, so every trade was a question for the owner in Organize, or for the AI model. There was also no category to put one in, so the model suggested new names for them.

## Decision

**Four categories belong to the system:** Investments, and below it Investment Buys, Investment Sells and Dividends. They work like Income and Transfer: they can be renamed, not deleted or moved. The owner can add more under Investments.

**Trades file themselves.** `CreateTradePair` is the one place that saves a trade, whether the owner records it, a statement contains it or a bank reports it. It puts both sides under Investment Buys or Investment Sells, by the direction of the holding, unless a rule already chose a category. Trades never reach Organize or a model.

**Other investment activity follows the same order as bank transactions:** the owner's rules, a transfer the institution reports, the owner's earlier choices, the institution's own kind. A dividend that arrives goes to Dividends, interest and capital gains to Income, fees to Fees & Charges. `InvestmentCategory` holds this list, in Plaid's words. A reward in coins has no kind of its own, so the owner files the first one and the next ones follow.

**In reports** Investment Buys and Investment Sells are neither income nor spending, like Transfer. Everything else under Investments counts as income when money comes in and as spending when it goes out. `txn_in_uncounted_category` and `txn_in_income_category` decide this in the database, `IsUncountedCategory` and `IsIncomeCategory` in Go, and one test compares them.

## Alternatives

- *Leave trades without a category and hide them from Organize.* Then the owner cannot find or total them by category.
- *Let the owner choose which category means a buy.* It is a setting nobody needs: renaming does the same.
- *Put buys and sells under Transfer.* The money does not go to another account, and the check for unmatched transfers would report each of them.

## Consequences

Migration 87 adds the categories, takes over existing ones with these names, and files the trades already in the book. A trade that has a category, or that the owner left without one, stays as it is. Going back to the previous version keeps the categories as ordinary ones.

See `TestMigration000087_FilesTradesAlreadyInTheBook`, `TestSyncItem_FilesInvestmentActivity`, `TestInvestmentCategoriesInReports` and `TestInvestmentActivity`.
