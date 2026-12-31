# Working on Offbook

Offbook is one family's own book, not a commercial product. Read [what it is for](docs/ROADMAP.md) before designing anything, and the [product contract](docs/product/PRODUCT-CONTRACT.md) before changing behavior. Edit this file directly. `CLAUDE.md` is its symlink.

## From issue to release

Follow [the delivery guide](docs/dev/agent-communication-protocol.md). In short:

- Work on a branch and open a PR. Never push to main, force-push or discard someone else's changes.
- Get approval before changing permissions, credentials, external data flows, storage, CI or deployment.
- Merge once checks and an independent review pass on the same commit. Leave both package versions alone except in a release or hotfix PR.
- Update affected docs in the same PR. Record a significant decision in [docs/ADR](docs/ADR/). When one replaces another, link both ways and say what it replaces.
- Public text uses synthetic data only.

## Run and verify

See [local setup](README.md#quick-start), [acceptance tests](docs/QA.md) and [Colima](docs/dev/colima.md).

| Directory | Commands |
| --- | --- |
| Root | `docker compose up --build`, `make help`, `make qa-journeys`, `make backup-drill` |
| backend | `make dev`, `make stop`, `make smoke`, `make test`, `make lint`, `make verify`, `make contract-check` |
| frontend | `pnpm install --frozen-lockfile`, `pnpm dev`, `pnpm lint`, `pnpm test`, `pnpm build` |

- Use `command make` where a shell function shadows make.
- Load configuration through `config.Load()` and update the env examples with it. An explicit `DATABASE_URL` overrides the `APP_ENV` default. Never point tests at a live book.
- Removing a backend route removes or moves every frontend caller in the same PR. `make contract-check` finds the rest.

## Migration Safety

- Add a six-digit `backend/migrations/NNNNNN_slug.up.sql` file. Migrations only go forward and a released one never changes ([ADR 0048](docs/ADR/0048-forward-migrations.md)). From backend, run `make schema` and commit the generated [schema](docs/db/schema.md).
- Keep the owner's data and choices. Say so when a migration drops data: only the [backup](docs/ops/backup-restore.md) taken before the upgrade brings it back.

## Money and privacy

- Preserve exact decimals, original bank records and manual edits. An import or sync can run twice without changing the result. Tell a missing quantity, a missing price and a confirmed zero apart.
- Derive identity from the session. A household sees an account only as its owner shares it: not shared (`private`), in household reports (`reports_only`) or fully readable (`full_read`). See [ADR 0065](docs/ADR/0065-household-sharing-levels.md).
- In development and QA use `PLAID_ENV=sandbox` with its own client ID, secret and `PLAID_TOKEN_KEY`. See [Plaid setup](docs/ops/plaid-production.md).

Follow the [Go](.claude/rules/go-backend.md), [database](.claude/rules/database.md), [frontend](.claude/rules/frontend.md) and [testing](.claude/rules/testing.md) rules, and check [architecture](docs/ARCHITECTURE.md) before moving a boundary.
