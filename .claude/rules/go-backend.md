---
paths:
  - "backend/**/*.go"
---

# Go Backend Rules
- Handlers: parse request → call service → return JSON. No business logic in handlers.
- Response envelope: every handler wraps. Success-list → `{"data": [...], "total": N}`; success-single → `{"data": {...}}`; error → `{"error": "...", "code": "..."}`. No bare-object responses, including infra/health.
- Services: receive repository interfaces as constructor args. Never instantiate DB directly.
- Repositories: GORM calls only. Return domain models, not GORM-specific types.
- Never query inside a loop over accounts, holdings, files or rows. Read each kind of data once per request, then match in memory. Do not call a SQL function once per row of a growing table. The number of SQL queries must not depend on how many records there are.
- Money: shopspring/decimal everywhere. Never float64 for monetary values.
- Errors: services return domain errors (ErrAccountNotFound, ErrDuplicateTransaction).
  Handlers map domain errors to HTTP status codes.
- Naming: receiver names are short (1-2 chars). Interface names don't start with I.
- Auth: handlers derive `user_id` from the session, never from request body/query. Repositories that read user-owned tables take `user_id` as a parameter and filter on it.
- Reports, budgets and goals take a `repository.Book` and read only its accounts (ADR-0044). `internal/service/household` is the only place that builds a book spanning users.
- **Removing a handler / Register call requires migrating its frontend callers in the same PR.** See "Frontend↔Backend Contract Discipline" in AGENTS.md. `make contract-check` enforces this; the CI job fails fast if a route disappears from the backend but `frontend/src/api/*.ts` still references it.
