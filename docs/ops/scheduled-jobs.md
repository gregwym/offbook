# Scheduled Jobs

Offbook runs periodic maintenance in-app via a single job runner
(`internal/service/jobs`, [ADR-0020](../ADR/0020-in-app-job-runner.md)). This is
separate from the **backup** timer (systemd, `infra/backup`) and the
**auto-deploy** timer (systemd, `infra/auto-deploy`), which are host-level and
must survive an app crash.

## Jobs that run in-app

| Job | Interval | What it does |
|---|---|---|
| `household-purge` | daily | Seals in-grace member rows whose grace window elapsed and removes their `account_shares` (privacy promise, ADR-0007). Idempotent. |
| `price-refresh` | daily | Refreshes prices/FX for users who opted in via Settings (ADR-0014 §3). |
| `ingestion-jobs-purge` | daily | Reclaims abandoned AI-import staging payloads: an `ingestion_jobs` row left at `status='extracted'` past the retention window (7 days) has its staged `extraction` JSONB nulled and moves to a terminal `failed` state. The audit row survives (append-only). |
| `plaid-transaction-sync` | hourly, starting 3 minutes after boot | Checks active connections for accounts, bank transactions, holdings and investment transactions under the [existing product rules](plaid-production.md#connecting-an-institution). Skips busy connections and those awaiting reauthorization. Retries temporary failures on the next pass. See [ADR 0033](../ADR/0033-hourly-plaid-sync.md). |
| `disk-space-check` | every 6h | Alerts when free disk space on `DISK_CHECK_PATH` (default `/`) drops below `LOW_DISK_THRESHOLD_PCT` (default 10%). |

Automatic transaction classification is not a scheduled daily job. Changed rows committed by sync, imports, manual entry and investment history persist work in `classification_work_items`; the background worker wakes after commit, recovers unfinished items at startup and retries due items without depending on a browser. Confirmed manual Organize analysis jobs persist in `classification_analysis_jobs` and reuse the same work queue (`kind = 'manual'`), worker recovery loop and UTC-day request counter in `classification_budget_days`, so closing the browser or restarting the server continues progress and supports pause, continue and retrying only unfinished groups. Full re-analysis also makes one budgeted global category review request through the same worker and counter; its result stays suggestions-only on the job, and a failed summary retries without re-sending completed groups. Discarding a round marks only that owner-identified job discarded, stops future batches, clears its manual queue and round-owned cached suggestions/summary, and leaves automatic work, applied decisions, undo runs and spent budget calls untouched; worker writes and recovery skip discarded jobs. See [ADR 0022](../ADR/0022-ai-transaction-categorization.md) and [ADR 0035](../ADR/0035-category-patterns.md).

When Plaid is configured, look for `[job] plaid-transaction-sync: registered interval=1h0m0s initial_delay=3m0s` at startup. This confirms the schedule. The outcome below is logged separately after each run.

## How to see when a job last ran

Every run logs one line with a `[job]` prefix — outcome and duration on success,
`FAILED` with the error on failure:

```
[job] household-purge: ok in 12ms — purged 2 members, removed 3 account_shares
[job] household-purge: ok in 8ms — nothing to purge
[job] price-refresh: ok in 1.4s — refresh pass complete
[job] household-purge: FAILED after 40ms: purge: <error>
```

A failure also emits a distinct alert line and, when a notifier is configured
(#360, see `docs/ops/monitoring.md`), a real push notification via ntfy and/or
a generic webhook:

```
[job][ALERT] offbook job failed: household-purge: purge: <error>
```

Set `NOTIFY_NTFY_URL` and/or `NOTIFY_WEBHOOK_URL` to enable real delivery;
neither set means alerts are logged only. Alerts are throttled per-subject
(`NOTIFY_THROTTLE_MINUTES`, default 360) so a repeatedly failing job pages once
per window, not every run.

### Reading the logs

- **Docker / compose deploy** (dev or prod flavor):

  ```sh
  docker compose -p offbook      logs backend | grep '\[job\]'   # dev
  docker compose -p offbook-prod logs backend | grep '\[job\]'   # prod
  # follow live:
  docker compose -p offbook-prod logs -f backend | grep --line-buffered '\[job\]'
  ```

- **Just the failures/alerts:**

  ```sh
  docker compose -p offbook-prod logs backend | grep '\[job\]\[ALERT\]'
  ```

- **Running the server directly** (`make dev`): the same lines go to
  `/tmp/offbook-server.log` (`command make logs`).

## Running a job manually

Two jobs also have standalone CLIs for an out-of-band run (the in-app jobs don't
replace them):

```sh
cd backend && go run ./cmd/household-purge

# AI-staging purge — dry-run by default; --apply to execute:
cd backend && go run ./cmd/ingestion-jobs-purge                     # dry run
cd backend && go run ./cmd/ingestion-jobs-purge --apply             # purge
cd backend && go run ./cmd/ingestion-jobs-purge --retention-days 14 # custom window
```

## Failure handling

A job failure is logged, alerted through the `Notifier` seam, and — because
panics are recovered per run — never crashes the server or the other jobs. The
M13 notifier (#360) is wired in `cmd/server/main.go` via
`internal/service/notify.Build(cfg, log.Printf)`, replacing `jobs.LogNotifier`;
see `docs/ops/monitoring.md` for the full alerting surface (job failures,
Plaid item errors, backup/deploy failures, low disk) and env vars.
