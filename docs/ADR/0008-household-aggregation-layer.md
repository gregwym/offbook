# ADR 0008: Household Aggregation Layer

## Status

Superseded by [ADR 0044](0044-one-book.md). The full text is in the git history of this file.

## What still holds

Sharing is per account: `private`, `balance_only` or `balance_and_txns`. A household sees sums, never a member's transactions. A `balance_only` account counts toward balances and stays out of spending. Its missing price makes the total partial without naming the holding; only the exchange rate for its own balance currency is suggested.
