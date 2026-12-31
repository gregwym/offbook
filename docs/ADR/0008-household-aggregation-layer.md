# ADR 0008: Household Aggregation Layer

## Status

Superseded by [ADR 0044](0044-one-book.md). The full text is in the git history of this file.

## What still holds

Sharing is per account: not shared (`private`), `reports_only` or `full_read` ([ADR 0065](0065-household-sharing-levels.md)). Every shared account counts in every household report and plan. Only a `full_read` account's transactions, merchants and holdings may be named; a `reports_only` account's missing price makes the total partial without naming the holding, and only the exchange rate for its own balance currency is suggested.
