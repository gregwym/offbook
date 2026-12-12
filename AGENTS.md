# Working on Offbook

Start with the [product vision and plan](docs/ROADMAP.md) and [delivery guide](docs/dev/agent-communication-protocol.md). Edit this file directly. `CLAUDE.md` is its symlink.

## From issue to release

- Search [Issues](https://github.com/gregwym/offbook/issues) and open PRs before starting. One active owner and worktree per module. Queue related reports together. Sequence edits to shared files under one owner.
- Pick a [milestone](https://github.com/gregwym/offbook/milestones) by user impact and dependencies. State the user action, expected result, neighboring case, exclusions and risk. Reproduce bugs with sanitized fixtures. File unrelated findings separately.
- Use a branch and PR. Never push directly to main, force-push or discard someone else's changes. Get approval before changing permissions, credentials, external data flows, dependencies, CI, deployment, storage or destructive operations.
- Every PR needs passing checks and independent review of the same head before squash merge. Recheck after any push. Record test results, limits, release impact and rollback on the PR. Use synthetic data only in public evidence.
- Update affected docs in the same PR. Check them against the implementation before merging. Record significant architectural decisions in [docs/ADR](docs/ADR/) with context, alternatives and consequences. When a decision changes, keep the original, link both records to each other and mark exactly what the new decision supersedes.
- Leave both package versions unchanged in feature and UX PRs. Bump them once per [batch release](docs/dev/agent-communication-protocol.md#release-checklist). Ship production hotfixes separately.

## Run and verify

See [local setup](README.md#quick-start), [QA isolation and browser tests](docs/QA.md) and [Colima](docs/dev/colima.md). Run infrastructure in Docker. Keep project tools in the repo.

| Directory | Commands |
| --- | --- |
| Root | `docker compose up --build`, `make help`, `make qa-smoke`, `make qa-journeys`, `make backup-drill` |
| backend | `make dev`, `make stop`, `make smoke`, `make test` (race, serial), `make lint`, `make verify`, `make contract-check` |
| frontend | `pnpm install --frozen-lockfile`, `pnpm dev`, `pnpm lint`, `pnpm test`, `pnpm build` |

Use `command make` where a shell function shadows make. Stop dev servers by port with `make stop`. Keep local overrides in ignored env files. Update examples when configuration changes.

- Load configuration through `config.Load()`. Keep dev, QA, test and production databases separate. An explicit `DATABASE_URL` overrides `APP_ENV` defaults. Never point tests at a live book.
- Remove or migrate every frontend caller in the same PR as any backend route removal. Check `frontend/src/api`, the router snapshot and `make contract-check`.

## Migration Safety

- Use paired six-digit `backend/migrations/NNNNNN_slug.{up,down}.sql` files. From backend, run `go run ./cmd/migrate up`, `make migrate-roundtrip` and `make schema`. Commit the generated [schema](docs/db/schema.md), never hand-edit it.
- Expand, migrate, then contract in separately deployable stages compatible with the live version. Call out destructive changes explicitly. Down migrations cannot restore deleted data. See [recovery](docs/ops/backup-restore.md) and [rollback](docs/ops/deploy-rollback.md).

## Money and privacy

- Preserve exact decimals, original evidence, manual edits and retry safety. Reconcile against dated observations. Distinguish missing quantities, missing prices and confirmed zero. See the [product contract](docs/product/PRODUCT-CONTRACT.md).
- Derive identity from the session. Keep personal and household books separate. Respect per-account `private`, `balance_only` and `balance_and_txns` choices. Use the household aggregator for cross-user summaries. Exclude private accounts, raw transactions, PII and members in grace from live aggregates. Preserve historical contributions. Check [membership](docs/ADR/0007-member-lifecycle.md) and [aggregation](docs/ADR/0008-household-aggregation-layer.md).
- In dev and QA use `PLAID_ENV=sandbox`, isolated `PLAID_CLIENT_ID` and `PLAID_SECRET`, and a separate `PLAID_TOKEN_KEY` (generate with `openssl rand -hex 32`). Start at Accounts → Add account → Connect an institution. Exercise OAuth return, retry and repeat sync. Keep category mappings in reversible data migrations. See [production setup](docs/ops/plaid-production.md) for self-hosters.
- Follow the [Go](.claude/rules/go-backend.md), [database](.claude/rules/database.md), [frontend](.claude/rules/frontend.md) and [testing](.claude/rules/testing.md) rules. Consult [architecture](docs/ARCHITECTURE.md) and [decisions](docs/ADR/) before changing a contract.
