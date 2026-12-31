---
paths:
  - "backend/**/*_test.go"
  - "frontend/**/*.test.ts"
  - "frontend/**/*.test.tsx"
---

# Testing Rules
- Go tests: table-driven. Use subtests with t.Run().
- Integration tests: use a test PostgreSQL database (Docker or testcontainers).
- Test names: Test{Function}_{scenario} e.g. TestCreateAccount_DuplicateName.
- No mocks for the database — use a real test DB.
- Household privacy tests: a change to what a book covers or how a report reads it must keep `internal/service/household/book_test.go` asserting that private accounts are excluded, `reports_only` accounts count in totals but never by merchant, holding or line detail, only `full_read` accounts are named, and a former member's accounts are gone. Household detail drawers (`TestHouseholdBatch2_*`) keep named rows, counts and names to `full_read` accounts, report the `reports_only` part as one unnamed amount that equals the summary figure, and answer every non-`full_read` account ledger with the same 404 as a nonexistent id; the query guard covers the new household reads.
- Multi-tenant tests: any new repository read path must include a test that a different user's data is not returned.
