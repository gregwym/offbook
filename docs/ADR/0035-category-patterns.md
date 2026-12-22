# ADR 0035 · Merchant patterns and category proposals

## Status

Superseded by [ADR 0043](0043-one-classification-flow.md). The full text is in the git history of this file.

## What still holds

Ask about merchants, not single transactions. The model may propose a missing category, which is created only after confirmation. Money in Income or one of its subcategories is income, not a refund (`txn_in_income_category`, migration 79).
