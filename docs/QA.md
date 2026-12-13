# Testing Offbook

Every PR needs passing CI and an independent review on its current head. Check the user action and a neighboring case against the [product contract](product/PRODUCT-CONTRACT.md). Reproduce the original failure before verifying the fix. Use synthetic data, separate books and Plaid Sandbox. For a visible change, check desktop and mobile, including error and retry states.

The [monthly scenario](product/DAILY-DRIVER-V1.md) and [maturity evidence](product/EXPERIENCE-MATURITY-GATE.md) govern completion of [#423](https://github.com/gregwym/offbook/issues/423). Its closure guard remains in force.

## Worktree and environment isolation

Use a clean, separate worktree at the reviewed commit. Keep its browser profile, ports, containers and database volumes separate from development and production. Use an unused directory name and replace `<reviewed-sha>` with the actual commit.

```sh
git worktree add --detach ../offbook-qa <reviewed-sha>
cd ../offbook-qa
```

QA tooling requires a visible QA-mode signal. The default signal is running from a worktree whose directory name is `offbook-qa` or ends in `-qa`. If a scoped QA run must happen elsewhere, explicitly set:

```sh
export OFFBOOK_ROLE=qa
```

Helper scripts refuse to run without one of those signals, making accidental dev/QA role mixing visible.

Default isolated QA stack:

```sh
cp .env.qa.example .env.qa
# Edit .env.qa with a QA-only SESSION_SECRET and optional QA-only Plaid sandbox keys.
docker compose -p offbook-qa -f docker-compose.yml -f docker-compose.qa.yml up -d --build
```

QA service URLs:

- Frontend: `http://localhost:15173`
- Backend: `http://localhost:18000`
- Postgres host port: `15432`

The QA compose project name (`offbook-qa`) gives QA separate containers and Docker-managed identity. The QA compose override gives QA separate host ports and a dedicated `qa_postgres_data` named volume, so the QA database is isolated even if someone accidentally runs the QA stack from the main development worktree. A separate worktree is still required to avoid file and branch conflicts with the development agent.

The QA backend runs with `APP_ENV=qa` and defaults to the `offbook_qa` database. The init scripts create `offbook_qa` alongside `offbook_dev` and `offbook_test` on a fresh Postgres volume.

The backend container runs migrations on boot when `MIGRATIONS_PATH=/app/migrations` is set. On a cold QA volume, `docker compose -p offbook-qa -f docker-compose.yml -f docker-compose.qa.yml up -d --build` should leave the DB migrated and `/setup/admin` renderable.

Stop the QA stack when done:

```sh
docker compose -p offbook-qa -f docker-compose.yml -f docker-compose.qa.yml down
```

To reset only QA data, remove the QA volume after stopping the QA stack:

```sh
docker volume rm offbook-qa_qa_postgres_data
```

Use a dedicated Chrome profile for QA, for example under `/private/tmp/offbook-qa-chrome-profile`, so cookies and local storage do not bleed between development and QA.

## QA Environment And Credentials

The QA compose override loads backend environment from `.env.qa` and `.env.qa.local`, not the repo-root `.env`. This keeps QA Plaid sandbox credentials and `PLAID_TOKEN_KEY` separate from development. `.env.qa.local` is generated or edited locally and is gitignored.

`SESSION_SECRET` is intentionally blank in `.env.qa.example`. Set it to a QA-only value before booting the QA stack:

```sh
openssl rand -hex 32
```

Backend startup and `command make acceptance` refuse known placeholder values such as `replace-with-*`, `change-me`, and `changeme`.

QA persona emails are fixed. Passwords are derived from `QA_SECRET` by the acceptance fixture loader, so they are reproducible without committing plaintext credentials. If `QA_SECRET` is absent, `command make acceptance` writes a generated value to `.env.qa.local`; use that file for manual login during the same QA run.

Default personas:

| Persona | Email | Purpose |
| --- | --- | --- |
| Primary admin | `qa-admin@offbook.local` | First `/setup/admin` user, owner-level household flows, settings, invites |
| Contributor | `qa-contributor@offbook.local` | Household member with own accounts and share settings |
| Viewer | `qa-viewer@offbook.local` | View-only/member lifecycle and aggregate visibility checks |
| Solo user | `qa-solo@offbook.local` | Personal-only scope and no-household empty states |

The fixture loader provisions these personas idempotently:

```sh
node acceptance/fixtures/bootstrap.mjs
```

`command make acceptance` invokes the loader before running browser suites. If a test needs a one-off user, use a `qa+<suite>-<timestamp>@offbook.local` address and keep it inside the isolated QA stack.

## Evidence and issue filing

Record the reviewed commit, fixture, actions, expected and observed results, checks, relevant screenshots or traces, and remaining uncertainty on the PR. Link the Actions run. Keep real account details out of evidence. Search existing issues before filing a regression. Attach the reproduction, severity and regression test to the matching issue, then verify the original path before closing.

## Severity

- P0: privacy leak, auth bypass, cross-user data exposure, destructive action without confirmation.
- P1: crash, blank page, broken login/signup, impossible core workflow, incorrect financial total.
- P2: major responsive/layout failure, inaccessible primary action, misleading privacy or sharing state.
- P3: polish, copy mismatch, minor visual drift, weak empty state, nonblocking accessibility issue.

## Standard QA Run

1. Read the product contract files.
2. Check worktree and branch.
3. Compare the PR head to its base, or the release candidate to the last published commit.
4. Check open GitHub issues to avoid duplicates.
5. Start or confirm the isolated QA compose stack and backend health.
6. Log in with the test personas required for the run.
7. Run `command make acceptance`, or `command make qa-smoke` for a baseline-only run, then add changed-route checks as needed.
8. Run targeted workflow checks from the design contract.
9. Check privacy and returned fields against the isolated API and database.
10. File or update issues with evidence and `Found At`.
11. Add or update acceptance tests when a core requirement is stable enough to automate.
12. Record the independent verdict on the exact PR head.

See `acceptance/smoke/baseline.spec.ts` for baseline routes, allowed unauthenticated probes and API failure checks.

Browser checks:

- Desktop: `1280x900`.
- Mobile: `393x852` with iPhone Safari user agent.
- Use Playwright headless Chromium unless a bug specifically requires another browser.
- Use the isolated QA frontend URL, normally `http://localhost:15173`.
- Capture uncaught exceptions, console errors, blank page state, network 5xx responses, and horizontal overflow.
- For mobile, verify primary controls remain visible and usable.

## Acceptance Test Suites

The [CI workflow](../.github/workflows/ci.yml) runs baseline smoke and acceptance journeys on PRs and main pushes, separately from `make verify`. The default Playwright configuration excludes cold start and soak. Tests requiring optional credentials can skip. Inspect the actual results before claiming coverage.

Location:

- Browser/API acceptance tests: `acceptance/`.
- Test fixtures and personas: `acceptance/fixtures/`.
- Reports and screenshots: ignored output under `acceptance/reports/`.

Command:

```sh
command make acceptance
```

Discover root-level QA commands with:

```sh
command make help
```

The following shortcuts assume dependencies, Chromium and personas are already installed by `make acceptance` or the CI setup. Run only the baseline suite:

```sh
command make qa-smoke
```

Run the default journeys, as PR CI does:

```sh
command make qa-journeys
```

Run one suite or spec pattern:

```sh
command make qa-suite QA_SUITE=plaid
pnpm --dir acceptance exec playwright test plaid
OFFBOOK_ROLE=qa pnpm --dir acceptance exec playwright test smoke/baseline.spec.ts:19
```

Acceptance helpers that call `personaPassword()` load `.env.qa` and `.env.qa.local` as a side effect. Helpers that do not need persona passwords must call `loadQAEnv()` explicitly before reading `process.env`; the Plaid helper does this because Plaid credentials normally live in `.env.qa.local`.

The direct SQL persona bootstrap is only a fixture loader. It does not test `/setup/admin`, `/auth/signup`, `/auth/signup-with-invite`, or invite acceptance. Those first-boot product paths live in the opt-in cold-start suite, which is ignored by default because it resets QA data:

```sh
OFFBOOK_ROLE=qa QA_COLD_START=1 pnpm --dir acceptance exec playwright test auth/setup.cold-start.spec.ts
```

Default suites must not mutate the four shared personas. Write-heavy suites use `createThrowawayUser({ suite })` from `acceptance/fixtures/state.mjs` and clean up with `deleteThrowawayUsers(suite)`. If a run needs to scrub all mutable QA state and rebuild the shared personas, use:

```sh
OFFBOOK_ROLE=qa node acceptance/fixtures/bootstrap.mjs --reset
```

If a run needs true first-boot state without personas, use:

```sh
OFFBOOK_ROLE=qa node acceptance/fixtures/cold-start.mjs
```

### Stability soak (#631)

`acceptance/soak/stability.spec.ts` is an opt-in stability check used for the #423 audit. `playwright.config.ts` ignores `soak/` unless `QA_SOAK=1`, so neither the required smoke nor `make qa-journeys` runs it. Run it through the `QA journeys` workflow with `suite=soak` and `restart_between=true`:

1. **Seed phase** (`SOAK_PHASE=seed`). One throwaway user gets checking, savings, a credit card and a brokerage account. 200+ synthetic rows are imported through the CSV statement path. The book includes three confirmed transfers (one of them a card payment), refunds, a split, a pending row, rules, one manual category, a buy trade and a groceries budget. When Plaid Sandbox credentials are configured, it also links a Sandbox item. Then three rounds run. Each round re-imports every statement (all duplicates), imports the overlapping statements (round 1 adds only their new rows), re-syncs the Plaid item and runs "Apply rules". The figures after round 1 become the baseline, and that baseline is also checked against the fixture: row count, balances, the groceries budget actual and net worth. Rounds 2 and 3 must reproduce the baseline exactly. The baseline covers transaction counts, every account balance, the net-worth headline and completeness, month income/spending, month cash flow, spend per category, the budget actual and remaining, and the Budgets-page month total.
2. **Restart.** The workflow restarts only the backend container, on the same database volume, and waits for `/api/v1/health`. It records the container's start time before and after the restart in `reports/soak/restart.json`, and fails if the two are equal.
3. **Verify phase** (`SOAK_PHASE=verify`). It reloads the user from `acceptance/.soak/state.json`, which holds the email and ids but no password (the password is re-derived from `QA_SECRET`). It asserts the baseline before changing anything, runs one more round and asserts the baseline again.

Each phase writes `reports/soak/<phase>/soak-result.json`, uploaded in `qa-evidence`. It contains rounds with their import counts and durations, row counts, the figures and the total duration. The data is synthetic and contains no secrets. The seed phase's HTML report and screenshots are kept under `reports/seed-phase/`.

What it proves: in one run on the GitHub Actions `ubuntu-latest` runner against the isolated `offbook-qa` stack, repeated imports, rules passes and a backend process restart leave the ledger and every listed figure exactly unchanged. The run takes a few minutes; read the duration from `soak-result.json`. What it does not prove: anything about a long-running process, concurrent writers, a Postgres restart or real-bank data, or any reliability percentage. If the environment has no Plaid Sandbox credentials (the workflow does not provide any today), Plaid re-sync is skipped and `soak-result.json` says so.

Plaid sandbox acceptance must not drive the Plaid Link iframe. Use `acceptance/plaid/helper.mjs` to mint a public token through `/sandbox/public_token/create`, exchange it through `/api/v1/plaid/link/exchange`, then sync accounts and transactions through Offbook. The suite must assert accounts and transactions land for the signed-in QA user, and a second transaction sync inserts zero new rows. For the browser path, start at Accounts → Add account → Connect an institution. Use the Link test double for the OAuth return journey. Check that Link opens without an Offbook search, cancellation shows manual entry, Back stays on the picker and only an explicit investment retry requests Investments alone. A Link error should offer retry. After exchange, retry only the import.

Coverage areas (check actual specs and skips for each run):

1. Auth and setup: first admin setup, invite-only signup, signin/signout, unauthorized redirects.
2. Personal finance core: create account, PII masking/reveal, create/categorize transaction, dashboard totals.
3. Plaid sandbox smoke: public-token helper, exchange, sync accounts, sync transactions, no duplicate rows on re-sync.
4. Budgets and goals: create budget, spend calculation, over-budget warning, savings goal contribution.
5. Investments: empty portfolio, crypto precision, allocation summary, CSV import happy path.
6. Household privacy: invite member, private/balance-only/balance-and-transactions visibility, aggregate-only household UI/API.
7. Household lifecycle: leave, grace, rejoin, last-owner protection, purge preserving historical aggregates.
8. AI privacy: personal/household context exclusions and context-preview parity with provider-bound payload.
9. Responsive contract: mobile overflow, scope switcher, AI composer, and primary tap targets.
